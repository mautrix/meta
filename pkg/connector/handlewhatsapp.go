package connector

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/proto/waArmadilloApplication"
	waTypes "go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/bridgev2/status"
	"maunium.net/go/mautrix/event"

	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"go.mau.fi/mautrix-meta/pkg/msgconv"
)

func (m *MetaClient) e2eeEventHandler(rawEvt any) bool {
	if m == nil || m.E2EEClient == nil {
		return false
	}
	log := m.UserLogin.Log
	switch evt := rawEvt.(type) {
	case *events.FBMessage:
		m.UserLogin.Log.Trace().
			Any("info", evt.Info).
			Any("transport", evt.Transport).
			Any("application", evt.FBApplication).
			Any("ig_transport", evt.IGTransport).
			Any("payload", evt.Message).
			Msg("Received WhatsApp message")
		if armadillo, ok := evt.Message.(*waArmadilloApplication.Armadillo); ok && evt.Info.IsFromMe {
			if metadataSync := armadillo.GetPayload().GetApplicationData().GetMetadataSync(); metadataSync != nil {
				return m.handleWAMetadataSync(metadataSync)
			}
		}
		if !m.Main.Bridge.QueueRemoteEvent(m.UserLogin, &EnsureWAChatStateEvent{
			JID:       evt.Info.Chat,
			Timestamp: evt.Info.Timestamp,
			IsFromMe:  evt.Info.IsFromMe,
			m:         m,
		}).Success {
			return false
		}
		return m.Main.Bridge.QueueRemoteEvent(m.UserLogin, &WAMessageEvent{FBMessage: evt, m: m}).Success
	case *events.UndecryptableMessage:
		log.Debug().
			Any("info", evt.Info).
			Bool("unavailable", evt.IsUnavailable).
			Str("decrypt_fail", string(evt.DecryptFailMode)).
			Msg("Received undecryptable WhatsApp message")
		if evt.DecryptFailMode == events.DecryptFailHide {
			return true
		}
		if !m.Main.Bridge.QueueRemoteEvent(m.UserLogin, &EnsureWAChatStateEvent{
			JID:      evt.Info.Chat,
			IsFromMe: evt.Info.IsFromMe,
			m:        m,
		}).Success {
			return false
		}
		return m.Main.Bridge.QueueRemoteEvent(m.UserLogin, &WAUndecryptableMessage{UndecryptableMessage: evt, m: m}).Success
	case *events.ChatPresence:
		m.handleWAChatPresence(m.Main.Bridge.BackgroundCtx, evt)
	case *events.Receipt:
		var evtType bridgev2.RemoteEventType
		switch evt.Type {
		case waTypes.ReceiptTypeRead, waTypes.ReceiptTypeReadSelf:
			evtType = bridgev2.RemoteEventReadReceipt
		case waTypes.ReceiptTypeDelivered:
			evtType = bridgev2.RemoteEventDeliveryReceipt
		case waTypes.ReceiptTypeSender:
			// Ignore
			return true
		default:
			log.Debug().
				Str("receipt_type", string(evt.Type)).
				Msg("Dropping unsupported WhatsApp receipt type")
			return true
		}
		targets := make([]networkid.MessageID, len(evt.MessageIDs))
		messageSender := *m.WADevice.ID
		if !evt.MessageSender.IsEmpty() {
			messageSender = evt.MessageSender
		}
		for i, id := range evt.MessageIDs {
			targets[i] = metaid.MakeWAMessageID(evt.Chat, messageSender, id)
		}
		return m.Main.Bridge.QueueRemoteEvent(m.UserLogin, &simplevent.Receipt{
			EventMeta: simplevent.EventMeta{
				Type:       evtType,
				LogContext: nil,
				PortalKey:  m.makeWAPortalKey(evt.Chat),
				Sender:     m.makeWAEventSender(evt.Sender),
				Timestamp:  evt.Timestamp,
			},
			Targets: targets,
		}).Success
	case *events.FBCallEvent:
		return m.handleWAFBCall(evt)
	case *events.OfflineSyncPreview:
		m.connectBackgroundWAEventCount.Store(uint32(evt.Messages))
	case *events.OfflineSyncCompleted:
		m.connectBackgroundWAOfflineSync.Set()
		log.Debug().Int("event_count", evt.Count).Msg("WhatsApp offline sync completed")
	case *events.Connected:
		log.Debug().Msg("Connected to WhatsApp socket")
		m.e2eeConnectWaiter.Set()
		m.e2eeLogoutRetried.Store(false)
		m.waState = status.BridgeState{StateEvent: status.StateConnected}
		m.sendBridgeState(m.waState)
		if m.waLastPresence == waTypes.PresenceAvailable {
			go func() {
				err := m.updateWAPresence(m.Main.Bridge.BackgroundCtx, waTypes.PresenceAvailable)
				if err != nil {
					log.Warn().Err(err).Msg("Failed to restore presence after connecting")
				}
			}()
		}
	case *events.Disconnected:
		log.Debug().Msg("Disconnected from WhatsApp socket")
		m.e2eeConnectWaiter.Clear()
		m.waState = status.BridgeState{
			StateEvent: status.StateTransientDisconnect,
			Error:      WADisconnected,
		}
		m.sendBridgeState(m.waState)
	case *events.CATRefreshError:
		if errors.Is(evt.Error, types.ErrPleaseReloadPage) && m.canReconnect() {
			log.Err(evt.Error).Msg("Got CATRefreshError, reloading page")
			go m.FullReconnect()
			return true
		}
		m.waState = status.BridgeState{
			StateEvent: status.StateUnknownError,
			Error:      WACATError,
			Message:    evt.PermanentDisconnectDescription(),
		}
		m.sendBridgeState(m.waState)
		if m.canReconnect() {
			go m.FullReconnect()
		} else {
			m.scheduleE2EEReconnect()
		}
	case events.PermanentDisconnect:
		retryE2EE := false
		switch e := evt.(type) {
		case *events.LoggedOut:
			if e.Reason == events.ConnectFailureLoggedOut && !e.OnConnect && m.canReconnect() {
				m.resetWADevice()
				log.Debug().Msg("Doing full reconnect after WhatsApp 401 error")
				go m.FullReconnect()
			} else if !m.e2eeLogoutRetried.Swap(true) {
				// Each retry registers a new device, so only retry once per connection.
				m.resetWADevice()
				retryE2EE = true
			}
		case *events.ConnectFailure:
			if e.Reason == events.ConnectFailureNotFound {
				if cli := m.E2EEClient; cli != nil {
					cli.Disconnect()
					err := m.WADevice.Delete(log.WithContext(m.Main.Bridge.BackgroundCtx))
					if err != nil {
						log.Err(err).Msg("Failed to delete WhatsApp device after 415 error")
					}
					m.resetWADevice()
					m.E2EEClient = nil
				}
				log.Debug().Msg("Reconnecting e2ee client after WhatsApp 415 error")
				go m.tryConnectE2EE(true)
			} else if e.Reason == events.ConnectFailureClientUnknown {
				m.resetWADevice()
				log.Debug().Msg("Doing full reconnect after WhatsApp 418 error")
				go m.FullReconnect()
			} else if e.Reason == events.ConnectFailureGeneric && m.canReconnect() {
				// WhatsApp 400 errors have been observed after outages, likely caused by the CAT being somehow wrong, do a full reconnect to get a new one
				log.Debug().Msg("Doing full reconnect after WhatsApp 400 error")
				go m.FullReconnect()
			} else {
				retryE2EE = true
			}
		}

		m.waState = status.BridgeState{
			StateEvent: status.StateUnknownError,
			Error:      WAPermanentError,
			Message:    evt.PermanentDisconnectDescription(),
		}
		m.sendBridgeState(m.waState)
		if retryE2EE {
			m.scheduleE2EEReconnect()
		}
	case *events.GroupInfo:
		portalKey := m.makeWAPortalKey(evt.JID)
		memberChanges := &bridgev2.ChatMemberList{
			MemberMap: make(map[networkid.UserID]bridgev2.ChatMember),
		}
		for _, userID := range evt.Join {
			memberChanges.MemberMap.Set(bridgev2.ChatMember{
				EventSender: m.makeWAEventSender(userID),
				Membership:  event.MembershipJoin,
			})
		}
		for _, userID := range evt.Leave {
			memberChanges.MemberMap.Set(bridgev2.ChatMember{
				EventSender:    m.makeWAEventSender(userID),
				Membership:     event.MembershipLeave,
				PrevMembership: event.MembershipJoin,
			})
		}
		if len(memberChanges.MemberMap) > 0 {
			eventMeta := simplevent.EventMeta{
				Type:      bridgev2.RemoteEventChatInfoChange,
				PortalKey: portalKey,
				Timestamp: evt.Timestamp,
			}
			if evt.Sender != nil {
				eventMeta.Sender = m.makeWAEventSender(*evt.Sender)
			}
			m.UserLogin.QueueRemoteEvent(&simplevent.ChatInfoChange{
				EventMeta: eventMeta,
				ChatInfoChange: &bridgev2.ChatInfoChange{
					MemberChanges: memberChanges,
				},
			})
		}
	default:
		log.Debug().Type("event_type", rawEvt).Msg("Unhandled WhatsApp event")
	}
	return true
}

func (m *MetaClient) handleWAChatPresence(ctx context.Context, evt *events.ChatPresence) {
	typingType := bridgev2.TypingTypeText
	timeout := 5 * time.Second
	if evt.Media == waTypes.ChatPresenceMediaAudio {
		typingType = bridgev2.TypingTypeRecordingMedia
	}
	if evt.State == waTypes.ChatPresencePaused {
		timeout = 0
	}

	m.UserLogin.QueueRemoteEvent(&simplevent.Typing{
		EventMeta: simplevent.EventMeta{
			Type:       bridgev2.RemoteEventTyping,
			LogContext: nil,
			PortalKey:  m.makeWAPortalKey(evt.Chat),
			Sender:     m.makeWAEventSender(evt.Sender),
			Timestamp:  time.Now(),
		},
		Timeout: timeout,
		Type:    typingType,
	})
}

func (m *MetaClient) handleWAMetadataSync(sync *waArmadilloApplication.Armadillo_ApplicationData_MetadataSyncNotification) bool {
	log := m.UserLogin.Log
	for _, action := range sync.GetActions() {
		chatAction := action.GetChatAction()
		if chatAction.GetChatDelete() == nil {
			log.Debug().Type("action_type", action.GetActionType()).Msg("Ignoring unsupported metadata sync action")
			continue
		}
		chatID := chatAction.GetChatID()
		if !strings.ContainsRune(chatID, '@') {
			chatID += "@" + waTypes.MessengerServer
		}
		chatJID, err := waTypes.ParseJID(chatID)
		if err != nil {
			log.Warn().Err(err).Str("chat_id", chatAction.GetChatID()).Msg("Failed to parse chat ID in metadata sync chat delete")
			continue
		}
		log.Debug().Stringer("chat_jid", chatJID).Msg("Handling chat delete from metadata sync")
		if !m.Main.Bridge.QueueRemoteEvent(m.UserLogin, &simplevent.ChatDelete{
			EventMeta: simplevent.EventMeta{
				Type:      bridgev2.RemoteEventChatDelete,
				PortalKey: m.makeWAPortalKey(chatJID),
			},
			OnlyForMe: true,
		}).Success {
			return false
		}
	}
	return true
}

func (m *MetaClient) handleWAFBCall(evt *events.FBCallEvent) bool {
	if evt.EventType != "missed" && evt.EventType != "ended" {
		return true
	}
	if !m.Main.Bridge.QueueRemoteEvent(m.UserLogin, &EnsureWAChatStateEvent{JID: evt.Chat, m: m}).Success {
		return false
	}
	return m.Main.Bridge.QueueRemoteEvent(m.UserLogin, &simplevent.Message[*events.FBCallEvent]{
		EventMeta: simplevent.EventMeta{
			Type:        bridgev2.RemoteEventMessage,
			PortalKey:   m.makeWAPortalKey(evt.Chat),
			Sender:      m.makeWAEventSender(evt.Actor),
			Timestamp:   evt.Timestamp,
			StreamOrder: evt.Timestamp.UnixMilli(),
		},
		ID:                 metaid.MakeWAMessageID(evt.Chat, evt.Actor, "call-"+cmp.Or(evt.ParentID, evt.ID)),
		Data:               evt,
		ConvertMessageFunc: convertWAFBCall,
	}).Success
}

func convertWAFBCall(_ context.Context, _ *bridgev2.Portal, _ bridgev2.MatrixAPI, evt *events.FBCallEvent) (*bridgev2.ConvertedMessage, error) {
	video := evt.CallType == "video"
	var body string
	if evt.EventType == "ended" {
		body = "Audio call"
		if video {
			body = "Video call"
		}
		seconds := int(evt.Duration.Seconds())
		if seconds >= 3600 {
			body = fmt.Sprintf("%s (%d:%02d:%02d)", body, seconds/3600, seconds/60%60, seconds%60)
		} else {
			body = fmt.Sprintf("%s (%d:%02d)", body, seconds/60, seconds%60)
		}
	}
	return &bridgev2.ConvertedMessage{
		Parts: []*bridgev2.ConvertedMessagePart{msgconv.CallLogToMatrix(body, video, evt.EventType == "missed")},
	}, nil
}
