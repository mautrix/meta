package connector

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/whatsmeow/types"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/status"

	"go.mau.fi/mautrix-meta/pkg/messagix/securehistory"
	"go.mau.fi/mautrix-meta/pkg/metaid"
)

var errEncryptedHistoryUnavailable = bridgev2.RespError(mautrix.MNotFound.WithMessage("Encrypted history backfill not set up"))

type historyReadState struct {
	readWatermark int64
	lastActivity  int64
}

func (m *MetaClient) historyDevice() *securehistory.Device {
	m.backfillLock.Lock()
	defer m.backfillLock.Unlock()
	return m.LoginMeta.HistoryDevice
}

func (m *MetaClient) canBackfillEncrypted() bool {
	if !m.Main.Config.E2EEBackfill {
		return false
	}
	device := m.historyDevice()
	return device != nil && device.ID != ""
}

const (
	encryptedHistoryAvailable = "available"
	encryptedHistorySkipped   = "skipped"
	encryptedHistoryRestored  = "restored"
)

func (m *MetaClient) encryptedHistoryState() string {
	if !m.Main.Config.E2EEBackfill || !m.LoginMeta.Platform.IsMessenger() {
		return ""
	}
	m.backfillLock.Lock()
	defer m.backfillLock.Unlock()
	if device := m.LoginMeta.HistoryDevice; device != nil && device.ID != "" {
		return encryptedHistoryRestored
	} else if device == nil && m.LoginMeta.HistorySkipped {
		return encryptedHistorySkipped
	}
	return encryptedHistoryAvailable
}

func (m *MetaClient) sendEncryptedHistoryState() {
	if state := m.UserLogin.BridgeState.GetPrevUnsent(); state.StateEvent == status.StateConnected {
		m.sendBridgeState(state)
	}
}

func (m *MetaClient) saveHistoryEpochs(ctx context.Context, fetchedDevice *securehistory.Device, epochs *securehistory.EpochDerivationSet) (*securehistory.Device, error) {
	if epochs == nil || len(epochs.Edges) == 0 {
		return fetchedDevice, nil
	}
	m.backfillLock.Lock()
	defer m.backfillLock.Unlock()
	previous := m.LoginMeta.HistoryDevice
	if previous == nil || previous.ID != fetchedDevice.ID {
		return nil, fmt.Errorf("history enrollment changed while fetching messages")
	}
	device, err := previous.WithEpochs(epochs)
	if err != nil {
		return nil, err
	}
	m.LoginMeta.HistoryDevice = device
	if err = m.UserLogin.Save(ctx); err != nil {
		return nil, fmt.Errorf("failed to save Messenger history epochs: %w", err)
	}
	return device, nil
}

func (m *MetaClient) queueEncryptedBackfill(ctx context.Context) error {
	if !m.Main.Bridge.Config.Backfill.Enabled || !m.Main.Bridge.Config.Backfill.Queue.AnyEnabled() {
		return nil
	}
	portals, err := m.Main.Bridge.DB.UserPortal.GetAllForLogin(ctx, m.UserLogin.UserLogin)
	if err != nil {
		return fmt.Errorf("failed to get user portals to queue backfill: %w", err)
	}
	tasks := make([]*bridgev2.ManualBackfill, 0, len(portals))
	for _, userPortal := range portals {
		portal, err := m.Main.Bridge.GetExistingPortalByKey(ctx, userPortal.Portal)
		if err != nil {
			return fmt.Errorf("failed to get existing portal by key: %w", err)
		} else if portal == nil || portal.MXID == "" || !portal.Metadata.(*metaid.PortalMetadata).ThreadType.IsWhatsApp() {
			continue
		}
		reopened, err := m.resetMessengerBackfill(ctx, portal.PortalKey)
		if err != nil {
			return fmt.Errorf("failed to reset Messenger backfill state for portal: %w", err)
		} else if !reopened {
			continue
		}
		tasks = append(tasks, &bridgev2.ManualBackfill{Source: m.UserLogin, Portal: portal})
	}
	go m.Main.Bridge.WakeupBackfillQueue(tasks...)
	return nil
}

type messengerHistoryCursor struct {
	Timestamp    int64  `json:"timestamp,omitempty"`
	OpenThreadID int64  `json:"open_thread_id,omitempty"`
	MessageID    string `json:"message_id,omitempty"`
}

func (m *MetaClient) fetchMixedHistory(ctx context.Context, params bridgev2.FetchMessagesParams) (*bridgev2.FetchMessagesResponse, error) {
	if params.ThreadRoot != "" {
		return nil, nil
	} else if !m.canBackfillEncrypted() {
		if params.Forward {
			return nil, nil
		} else if params.Task != nil && params.Task.FromQueue {
			return &bridgev2.FetchMessagesResponse{Pending: true}, nil
		}
		return nil, errEncryptedHistoryUnavailable
	} else if params.Forward {
		return m.fetchEncryptedCatchup(ctx, params)
	}
	var cursor messengerHistoryCursor
	if params.Cursor != "" {
		if timestamp, err := strconv.ParseInt(string(params.Cursor), 10, 64); err == nil {
			cursor.Timestamp = timestamp
		} else if err = json.Unmarshal([]byte(params.Cursor), &cursor); err != nil {
			return nil, fmt.Errorf("invalid Messenger history cursor: %w", err)
		}
	}
	openThreadID, showOpenHistory, err := m.Main.DB.GetOpenThreadKey(ctx, m.UserLogin.ID, metaid.ParseFBPortalID(params.Portal.ID))
	if err != nil {
		return nil, err
	} else if !showOpenHistory {
		openThreadID = 0
	}
	if cursor.OpenThreadID != 0 {
		if openThreadID == 0 {
			return &bridgev2.FetchMessagesResponse{Cursor: params.Cursor}, nil
		} else if cursor.OpenThreadID != openThreadID {
			return nil, fmt.Errorf("history predecessor changed")
		}
		return m.fetchFacebookHistory(ctx, params, openThreadID, &cursor)
	}
	params.Cursor = ""
	if cursor.Timestamp != 0 {
		params.Cursor = networkid.PaginationCursor(strconv.FormatInt(cursor.Timestamp, 10))
	}
	response, err := m.fetchEncryptedHistory(ctx, params)
	if err != nil || response == nil {
		return response, err
	}
	cursor.Timestamp, err = strconv.ParseInt(string(response.Cursor), 10, 64)
	if err != nil {
		return nil, err
	}
	if !response.HasMore && openThreadID != 0 {
		cursor = messengerHistoryCursor{OpenThreadID: openThreadID}
		response.HasMore = true
	}
	encoded, err := json.Marshal(cursor)
	if err != nil {
		return nil, err
	}
	response.Cursor = networkid.PaginationCursor(encoded)
	return response, nil
}

func (m *MetaClient) fetchEncryptedHistory(ctx context.Context, params bridgev2.FetchMessagesParams) (*bridgev2.FetchMessagesResponse, error) {
	device := m.historyDevice()
	if device == nil || device.ID == "" || params.ThreadRoot != "" {
		return nil, nil
	}
	timestamp := time.Now().Add(time.Minute).UnixMilli()
	if params.Cursor != "" {
		var err error
		timestamp, err = strconv.ParseInt(string(params.Cursor), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid Messenger history cursor: %w", err)
		}
	}
	var sameSecondAnchor bool
	if !params.Forward && params.AnchorMessage != nil {
		anchorTS := params.AnchorMessage.Timestamp.UnixMilli()
		if _, isWA := metaid.ParseMessageID(params.AnchorMessage.ID).(metaid.ParsedWAMessageID); isWA && anchorTS > 0 && anchorTS%1000 == 0 {
			anchorTS += 999
			sameSecondAnchor = true
		}
		timestamp = min(timestamp, anchorTS)
	}
	chat := params.Portal.Metadata.(*metaid.PortalMetadata).JID(params.Portal.ID)
	page, err := m.Client.GetSecureHistoryClient().FetchMessages(ctx, device, chat.User, true, timestamp, params.Count)
	if errors.Is(err, securehistory.ErrArchiveThreadNotFound) || (errors.Is(err, securehistory.ErrArchiveRangeRejected) && metaid.ParseFBPortalID(params.Portal.ID) == metaid.ParseUserLoginID(m.UserLogin.ID)) {
		zerolog.Ctx(ctx).Debug().Err(err).Msg("Messenger archive has no history for chat")
		return &bridgev2.FetchMessagesResponse{
			Cursor:  networkid.PaginationCursor(strconv.FormatInt(timestamp, 10)),
			Forward: params.Forward,
		}, nil
	} else if errors.Is(err, securehistory.ErrArchiveDeleted) || errors.Is(err, securehistory.ErrArchiveBackupMismatch) {
		m.clearHistoryDevice(ctx, device, err)
		return nil, err
	} else if err != nil {
		return nil, err
	}
	next := page.Range.Before
	if *page.Range.HasMoreBefore && next >= timestamp {
		return nil, fmt.Errorf("history cursor did not move backwards")
	}
	device, err = m.saveHistoryEpochs(ctx, device, page.Epochs)
	if err != nil {
		return nil, err
	}
	response := &bridgev2.FetchMessagesResponse{
		Messages:                make([]*bridgev2.BackfillMessage, 0, len(page.Messages)),
		Cursor:                  networkid.PaginationCursor(strconv.FormatInt(next, 10)),
		HasMore:                 *page.Range.HasMoreBefore,
		Forward:                 params.Forward,
		AggressiveDeduplication: true,
	}
	messages := page.Decrypt(ctx, device, chat.User, metaid.ParseUserLoginID(m.UserLogin.ID), chat.Server == types.GroupServer)
	var newestTimestamp int64
	for _, message := range messages {
		if params.Forward && params.AnchorMessage != nil && message != nil && message.Message != nil && message.Message.TimestampMS < params.AnchorMessage.Timestamp.UnixMilli() {
			continue
		}
		converted, err := m.convertArchiveMessage(ctx, params.Portal, message)
		if err != nil {
			zerolog.Ctx(ctx).Warn().Err(err).Str("message_id", message.ID).Msg("Failed to convert Messenger archive message")
			continue
		} else if converted != nil {
			response.Messages = append(response.Messages, converted)
		}
		newestTimestamp = max(newestTimestamp, message.Message.TimestampMS)
	}
	if sameSecondAnchor {
		for _, message := range response.Messages {
			if message.Timestamp.After(params.AnchorMessage.Timestamp) {
				message.Timestamp = params.AnchorMessage.Timestamp
			}
		}
	}
	response.Messages = sortArchiveMessages(ctx, response.Messages)
	if (params.Forward || params.AnchorMessage == nil) && len(response.Messages) > 0 {
		readState, _ := m.historyReadStates.Get(metaid.ParseFBPortalID(params.Portal.ID))
		response.MarkRead = readState.lastActivity > 0 && readState.readWatermark >= max(readState.lastActivity, newestTimestamp)
		if !response.MarkRead && readState.readWatermark > 0 {
			response.ReadUpTo = time.UnixMilli(readState.readWatermark)
		}
	}
	return response, nil
}

func sortArchiveMessages(ctx context.Context, messages []*bridgev2.BackfillMessage) []*bridgev2.BackfillMessage {
	slices.SortFunc(messages, func(a, b *bridgev2.BackfillMessage) int {
		return cmp.Or(a.Timestamp.Compare(b.Timestamp), cmp.Compare(a.ID, b.ID))
	})
	return slices.CompactFunc(messages, func(a, b *bridgev2.BackfillMessage) bool {
		if a.ID == b.ID {
			zerolog.Ctx(ctx).Debug().Str("message_id", string(a.ID)).Msg("Archive batch contained duplicate message")
			return true
		}
		return false
	})
}

func (m *MetaClient) fetchEncryptedCatchup(ctx context.Context, params bridgev2.FetchMessagesParams) (*bridgev2.FetchMessagesResponse, error) {
	meta := params.Portal.Metadata.(*metaid.PortalMetadata)
	readState, _ := m.historyReadStates.Get(metaid.ParseFBPortalID(params.Portal.ID))
	if params.AnchorMessage != nil && readState.lastActivity != 0 && readState.lastActivity <= meta.CheckedActivityTS {
		zerolog.Ctx(ctx).Debug().
			Int64("thread_last_activity_ts", readState.lastActivity).
			Msg("Thread activity was already caught up, skipping encrypted forward backfill")
		return nil, nil
	}
	var response *bridgev2.FetchMessagesResponse
	pageParams := params
	for {
		page, err := m.fetchEncryptedHistory(ctx, pageParams)
		if err != nil {
			if response == nil {
				return nil, err
			}
			zerolog.Ctx(ctx).Warn().Err(err).Msg("Failed to fetch more encrypted forward backfill, using fetched messages")
			response.Messages = sortArchiveMessages(ctx, response.Messages)
			return response, nil
		} else if page == nil {
			break
		} else if response == nil {
			response = page
		} else {
			response.Messages = append(response.Messages, page.Messages...)
			response.Cursor = page.Cursor
			response.HasMore = page.HasMore
		}
		pageParams.Count -= len(page.Messages)
		next, _ := strconv.ParseInt(string(page.Cursor), 10, 64)
		if !page.HasMore || pageParams.Count <= 0 || params.AnchorMessage == nil || next <= params.AnchorMessage.Timestamp.UnixMilli() {
			break
		}
		pageParams.Cursor = page.Cursor
	}
	if response == nil {
		return nil, nil
	}
	response.Messages = sortArchiveMessages(ctx, response.Messages)
	if readState.lastActivity > meta.CheckedActivityTS {
		response.CompleteCallback = func() {
			meta := params.Portal.Metadata.(*metaid.PortalMetadata)
			if readState.lastActivity > meta.CheckedActivityTS {
				meta.CheckedActivityTS = readState.lastActivity
				if err := params.Portal.Save(ctx); err != nil {
					zerolog.Ctx(ctx).Warn().Err(err).Msg("Failed to save checked thread activity")
				}
			}
		}
	}
	return response, nil
}

func (m *MetaClient) clearHistoryDevice(ctx context.Context, device *securehistory.Device, reason error) {
	m.backfillLock.Lock()
	if m.LoginMeta.HistoryDevice == nil || m.LoginMeta.HistoryDevice.ID != device.ID {
		m.backfillLock.Unlock()
		return
	}
	m.LoginMeta.HistoryDevice = nil
	zerolog.Ctx(ctx).Warn().Err(reason).
		Str("history_device_id", device.ID).
		Msg("Messenger encrypted history backup is no longer available, removing history device")
	if err := m.UserLogin.Save(ctx); err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to save user login after removing history device")
	}
	m.backfillLock.Unlock()
	m.sendEncryptedHistoryState()
}
