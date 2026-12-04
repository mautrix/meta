// mautrix-meta - A Matrix-Facebook Messenger and Instagram DM puppeting bridge.
// Copyright (C) 2024 Tulir Asokan
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

package connector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/simplevent"

	"go.mau.fi/mautrix-meta/pkg/messagix"
	"go.mau.fi/mautrix-meta/pkg/messagix/methods"
	"go.mau.fi/mautrix-meta/pkg/messagix/pushcrypto"
	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/messagix/useragent"
	"go.mau.fi/mautrix-meta/pkg/metaid"
)

var (
	_ bridgev2.PushableNetworkAPI          = (*MetaClient)(nil)
	_ bridgev2.BackgroundSyncingNetworkAPI = (*MetaClient)(nil)
)

var pushCfg = &bridgev2.PushConfig{
	Web: &bridgev2.WebPushConfig{VapidKey: "BIBn3E_rWTci8Xn6P9Xj3btShT85Wdtne0LtwNUyRQ5XjFNkuTq9j4MPAVLvAFhXrUU1A9UxyxBA7YIOjqDIDHI"},
}

var nativePushCfg = &bridgev2.PushConfig{
	FCM: &bridgev2.FCMPushConfig{SenderID: "622912139302"},
}

func (m *MetaClient) GetPushConfigs() *bridgev2.PushConfig {
	if session := m.LoginMeta.NativeSession; session != nil && session.AccessToken != "" && session.AppID == useragent.MessengerLiteAndroidAppID {
		return nativePushCfg
	}
	return pushCfg
}

func (m *MetaClient) RegisterPushNotifications(ctx context.Context, pushType bridgev2.PushType, token string) error {
	m.pushRegistrationLock.Lock()
	defer m.pushRegistrationLock.Unlock()
	if token == "" {
		return errors.New("empty push token")
	}
	if pushType == bridgev2.PushTypeFCM {
		return m.registerNativePush(ctx, token)
	} else if pushType != bridgev2.PushTypeWeb {
		return fmt.Errorf("unsupported push type %s", pushType)
	}
	meta := m.UserLogin.Metadata.(*metaid.UserLoginMetadata)
	if meta.PushKeys == nil {
		meta.GeneratePushKeys()
		err := m.UserLogin.Save(ctx)
		if err != nil {
			return fmt.Errorf("failed to save push key: %w", err)
		}
	}
	keys := messagix.PushKeys{
		P256DH: meta.PushKeys.P256DH,
		Auth:   meta.PushKeys.Auth,
	}
	cli := m.Client
	if cli == nil {
		return messagix.ErrClientIsNil
	}
	err := cli.Facebook.RegisterPushNotifications(ctx, token, keys)
	if errors.Is(err, types.ErrPleaseReloadPage) && m.canReconnect() {
		zerolog.Ctx(ctx).Debug().Msg("Doing full reconnect and retrying push registration")
		m.FullReconnect()
		if cli = m.Client; cli != nil {
			err = cli.Facebook.RegisterPushNotifications(ctx, token, keys)
		}
	}
	return err
}

func (m *MetaClient) registerNativePush(ctx context.Context, token string) error {
	if m.Client == nil || m.LoginMeta.NativeSession == nil {
		return bridgev2.ErrNotLoggedIn
	}
	if err := m.e2eeConnectWaiter.WaitTimeoutCtx(ctx, ConnectWaitTimeout); err != nil {
		return fmt.Errorf("waiting for encrypted push connection: %w", err)
	}
	client := m.Client
	e2eeClient := m.E2EEClient
	device := m.WADevice
	if client == nil || e2eeClient == nil || !e2eeClient.IsLoggedIn() || device == nil {
		return ErrNotConnected
	}
	session := m.LoginMeta.NativeSession
	if device.FacebookUUID != session.DeviceID {
		return errors.New("native push session does not match encrypted device")
	}
	if m.LoginMeta.NativePushKeys == nil {
		keys, err := pushcrypto.NewNativePushKeys(metaid.ParseUserLoginID(m.UserLogin.ID))
		if err != nil {
			return fmt.Errorf("failed to generate native push keys: %w", err)
		}
		m.LoginMeta.NativePushKeys = keys
		if err = m.UserLogin.Save(ctx); err != nil {
			m.LoginMeta.NativePushKeys = nil
			return fmt.Errorf("failed to save native push keys: %w", err)
		}
	}
	if err := client.Facebook.RegisterNativePushNotifications(ctx, session, token, m.LoginMeta.NativePushKeys); err != nil {
		return err
	}
	if m.LoginMeta.NativePushToken != token {
		m.LoginMeta.NativePushToken = token
		if err := m.UserLogin.Save(ctx); err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to save native push token")
		}
	}
	if err := e2eeClient.RegisterForPushNotifications(ctx, &messagix.NativePushConfig{AppID: session.AppID, DeviceID: session.DeviceID}); err != nil {
		return fmt.Errorf("failed to register encrypted native push: %w", err)
	}
	return nil
}

func (m *MetaClient) notifyBackgroundConnAboutEvent(isProcessing bool) {
	if ch := m.connectBackgroundEvt; ch != nil {
		select {
		case ch <- connectBackgroundEvent{isProcessing}:
		default:
		}
	}
}

type connectBackgroundEvent struct {
	isProcessing bool
}

func (m *MetaClient) pushMessageChat(parsed *methods.MetaMessageID) (int64, table.ThreadType) {
	if parsed.ChatType == 'g' {
		return parsed.ChatID, table.GROUP_THREAD
	} else if parsed.ChatType == 'c' {
		return parsed.ChatID ^ metaid.ParseUserLoginID(m.UserLogin.ID), table.ONE_TO_ONE
	}
	return parsed.ChatID, table.ONE_TO_ONE
}

func (m *MetaClient) ensurePushMessageReceived(ctx context.Context, pd *pushcrypto.DecryptedPushData, parsed *methods.MetaMessageID) error {
	if pd == nil || parsed == nil {
		return nil
	}
	log := zerolog.Ctx(ctx)
	msgID := parsed.String()
	part, err := m.Main.Bridge.DB.Message.GetFirstPartByID(ctx, m.UserLogin.ID, metaid.MakeFBMessageID(msgID))
	if err != nil {
		return fmt.Errorf("failed to look up push message %s: %w", msgID, err)
	} else if part != nil {
		log.Debug().
			Str("message_id", msgID).
			Str("chat_id", string(part.Room.ID)).
			Str("f_param", pd.Params["f"]).
			Stringer("event_id", part.MXID).
			Msg("Confirmed push message was bridged")
		return nil
	}
	chatID, threadType := m.pushMessageChat(parsed)
	portalKey := m.makeFBPortalKey(chatID, threadType)
	portal, err := m.Main.Bridge.GetExistingPortalByKey(ctx, portalKey)
	if err != nil {
		return fmt.Errorf("failed to get portal for push message %s: %w", msgID, err)
	}
	if portal == nil || !portal.Metadata.(*metaid.PortalMetadata).ThreadType.IsWhatsApp() {
		// Forward backfill of non-encrypted threads only works with bundled data (see fetchFacebookHistory),
		// so a chat resync can't fetch the message. Ask Meta to send the thread instead.
		log.Warn().
			Str("message_id", msgID).
			Int64("chat_id", chatID).
			Str("f_param", pd.Params["f"]).
			Msg("Push message wasn't bridged, requesting thread")
		if m.Client == nil {
			return fmt.Errorf("failed to request thread for push message %s: %w", msgID, bridgev2.ErrNotLoggedIn)
		}
		_, err = m.Client.ExecuteTasks(ctx, &socket.CreateThreadTask{
			ThreadFBID: chatID,
			SyncGroup:  1,
		})
		if err != nil {
			return fmt.Errorf("failed to request thread for push message %s: %w", msgID, err)
		}
		part, err = m.waitForPushMessage(ctx, msgID, 20*time.Second)
	} else {
		log.Warn().
			Str("message_id", msgID).
			Int64("chat_id", chatID).
			Str("f_param", pd.Params["f"]).
			Msg("Push message wasn't bridged, trying to backfill")
		res := m.UserLogin.QueueRemoteEvent(&simplevent.ChatResync{
			EventMeta: simplevent.EventMeta{
				Type:         bridgev2.RemoteEventChatResync,
				LogContext:   nil,
				PortalKey:    portalKey,
				CreatePortal: true,
			},
			LatestMessageTS: parsed.Time,
		})
		log.Debug().Any("result", res).Msg("Event handling result for push backfill")
		if !res.Success {
			return fmt.Errorf("failed to queue push backfill: %w", res.Error)
		}
		part, err = m.Main.Bridge.DB.Message.GetFirstPartByID(ctx, m.UserLogin.ID, metaid.MakeFBMessageID(msgID))
	}
	if err != nil {
		return fmt.Errorf("failed to look up push message %s after backfill: %w", msgID, err)
	} else if part != nil {
		log.Debug().
			Str("message_id", msgID).
			Str("chat_id", string(part.Room.ID)).
			Stringer("event_id", part.MXID).
			Msg("Confirmed push message was bridged after backfill")
	} else {
		log.Warn().
			Str("message_id", msgID).
			Msg("Push message still wasn't bridged after backfill")
	}
	return nil
}

func (m *MetaClient) waitForPushMessage(ctx context.Context, msgID string, timeout time.Duration) (*database.Message, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, nil
		case <-ticker.C:
			part, err := m.Main.Bridge.DB.Message.GetFirstPartByID(ctx, m.UserLogin.ID, metaid.MakeFBMessageID(msgID))
			if err != nil && ctx.Err() != nil {
				return nil, nil
			} else if err != nil || part != nil {
				return part, err
			}
		}
	}
}

func (m *MetaClient) ConnectBackground(ctx context.Context, params *bridgev2.ConnectBackgroundParams) error {
	log := zerolog.Ctx(ctx)
	var parsedMsgID *methods.MetaMessageID
	var envelope struct {
		pushcrypto.NativePushData
		Data pushcrypto.NativePushData `json:"data"`
	}
	var data *pushcrypto.DecryptedPushData
	var err error
	if json.Unmarshal(params.RawData, &envelope) != nil || (envelope.PIM == "" && envelope.Data.PIM == "") {
		data, err = m.LoginMeta.PushKeys.Decrypt(ctx, params.RawData)
	} else if envelope.Data.PIM != "" {
		data, err = m.LoginMeta.NativePushKeys.Decrypt(ctx, &envelope.Data)
	} else {
		data, err = m.LoginMeta.NativePushKeys.Decrypt(ctx, &envelope.NativePushData)
	}
	if err != nil {
		log.Warn().Err(err).Msg("Failed to decrypt push")
	} else if data != nil {
		parsedMsgID, err = methods.ParseMessageIDFull(data.MessageID)
		if err != nil || parsedMsgID == nil {
			log.Warn().
				Err(err).
				Str("orig_id", data.MessageID).
				Str("ts_param", data.Params["ts"]).
				Str("cc_param", data.Params["cc"]).
				Str("f_param", data.Params["f"]).
				Msg("Failed to parse push message ID")
		} else {
			log.Debug().
				Str("message_id", parsedMsgID.String()).
				Time("message_id_ts", parsedMsgID.Time).
				Int64("message_id_chat", parsedMsgID.ChatID).
				Int32("message_id_chat_type", parsedMsgID.ChatType).
				Int64("message_id_txn_id", parsedMsgID.TxnID).
				Str("orig_id", data.MessageID).
				Str("f_param", data.Params["f"]).
				Msg("Parsed message ID from push notification")
		}
	}

	evtChan := make(chan connectBackgroundEvent, 8)
	m.connectBackgroundWAOfflineSync.Clear()
	waOfflineSyncChan := m.connectBackgroundWAOfflineSync.GetChan()
	m.connectBackgroundEvt = evtChan
	defer func() {
		m.connectBackgroundEvt = nil
	}()

	go m.Connect(ctx)
	defer m.Disconnect()

	timer := time.NewTimer(10 * time.Second)
	anythingReceived := false
	isProcessing := false
	waCount := 0
	waDone := false
	for {
		select {
		case <-timer.C:
			log.Debug().
				Bool("fb_tables_received", anythingReceived).
				Bool("fb_table_processing", isProcessing).
				Bool("wa_queue_empty", waDone).
				Int("wa_message_count", waCount).
				Msg("Closing background connection due to timeout")
			if parsedMsgID == nil && m.LoginMeta.Platform.IsMessenger() && !m.connectBackgroundWAOfflineSync.IsSet() {
				return errors.New("encrypted offline sync did not complete")
			}
			return m.ensurePushMessageReceived(ctx, data, parsedMsgID)
		case <-ctx.Done():
			log.Debug().
				Bool("fb_tables_received", anythingReceived).
				Bool("fb_table_processing", isProcessing).
				Bool("wa_queue_empty", waDone).
				Int("wa_message_count", waCount).
				Msg("Closing background connection due to cancellation")
			return ctx.Err()
		case <-waOfflineSyncChan:
			waOfflineSyncChan = nil
			waDone = true
			waCount = int(m.connectBackgroundWAEventCount.Load())
			if (anythingReceived || waCount > 0) && !isProcessing {
				log.Debug().Msg("Extending background connection timeout by 1 second now that whatsapp offline sync is complete and we've received an event")
				timer.Reset(1 * time.Second)
			}
		case evt := <-evtChan:
			anythingReceived = true
			if evt.isProcessing {
				isProcessing = true
				log.Debug().Msg("Extending background connection timeout by 10 seconds due to starting processing an event")
				timer.Reset(10 * time.Second)
			} else {
				isProcessing = false
				if waDone {
					log.Debug().Msg("Extending background connection timeout by 2 seconds after finishing processing an event")
					timer.Reset(2 * time.Second)
				} else {
					log.Debug().Msg("Extending background connection timeout by 10 seconds after finishing processing an event")
					timer.Reset(10 * time.Second)
				}
			}
		}
	}
}
