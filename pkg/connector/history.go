package connector

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"time"

	"github.com/rs/zerolog"
	waTypes "go.mau.fi/whatsmeow/types"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
	"go.mau.fi/mautrix-meta/pkg/messagix/securehistory"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/metaid"
)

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
		m.LoginMeta.HistoryDevice = previous
		return nil, fmt.Errorf("failed to save Messenger history epochs: %w", err)
	}
	return device, nil
}

var errEncryptedHistoryUnavailable = errors.New("encrypted history backfill is not available")

var (
	EncryptedBackfillDelay          = 5 * time.Second
	EncryptedBackfillRetryDelay     = time.Minute
	EncryptedBackfillMaxRetryDelay  = 30 * time.Minute
	EncryptedBackfillBatchTimeout   = 5 * time.Minute
	EncryptedBackfillThreadWait     = time.Minute
	EncryptedBackfillMaxThreadWaits = 30
	EncryptedBackfillMaxFailures    = 3
)

func (m *MetaClient) encryptedBackfillEnabled() bool {
	return m.Main.Bridge.Config.Backfill.Enabled && m.Main.Bridge.Config.Backfill.Queue.AnyEnabled()
}

func (m *MetaClient) queueEncryptedBackfill(ctx context.Context) error {
	if !m.encryptedBackfillEnabled() {
		return nil
	}
	if stop := m.stopHistoryBackfill.Swap(nil); stop != nil {
		(*stop)()
	}
	m.historyBackfillLock.Lock()
	if m.LoginMeta.HistoryBackfillCompleted {
		m.LoginMeta.HistoryBackfillStart = 0
		m.LoginMeta.HistoryBackfillCompleted = false
	}
	err := m.UserLogin.Save(ctx)
	m.historyBackfillLock.Unlock()
	if err != nil {
		return err
	}
	m.startEncryptedBackfill()
	return nil
}

func (m *MetaClient) wakeupEncryptedBackfill(ctx context.Context) {
	if m.Main.Bridge.Config.Backfill.Queue.Enabled {
		m.Main.Bridge.WakeupBackfillQueue()
		return
	} else if !m.encryptedBackfillEnabled() || !m.canBackfillEncrypted() {
		return
	}
	m.historyBackfillLock.Lock()
	wasCompleted := m.LoginMeta.HistoryBackfillCompleted
	m.LoginMeta.HistoryBackfillCompleted = false
	err := m.UserLogin.Save(ctx)
	m.historyBackfillLock.Unlock()
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to save encrypted history backfill state")
	}
	if wasCompleted || m.stopHistoryBackfill.Load() == nil {
		m.startEncryptedBackfill()
	}
}

func (m *MetaClient) resumeEncryptedBackfill() {
	m.historyBackfillLock.Lock()
	completed := m.LoginMeta.HistoryBackfillCompleted
	m.historyBackfillLock.Unlock()
	if m.encryptedBackfillEnabled() && m.canBackfillEncrypted() && !completed {
		m.startEncryptedBackfill()
	}
}

func (m *MetaClient) startEncryptedBackfill() {
	log := m.UserLogin.Log.With().Str("action", "encrypted history backfill").Logger()
	ctx, cancel := context.WithCancel(log.WithContext(m.Main.Bridge.BackgroundCtx))
	if stop := m.stopHistoryBackfill.Swap(&cancel); stop != nil {
		(*stop)()
	}
	go func() {
		m.runEncryptedBackfill(ctx)
		m.stopHistoryBackfill.CompareAndSwap(&cancel, nil)
		cancel()
	}()
}

func sleepCtx(ctx context.Context, duration time.Duration) bool {
	select {
	case <-time.After(duration):
		return true
	case <-ctx.Done():
		return false
	}
}

func isHistoryAuthError(err error) bool {
	return errors.Is(err, types.ErrPleaseLogIn) ||
		errors.Is(err, httpclient.ErrTokenInvalidated) ||
		errors.Is(err, bridgev2.ErrNotLoggedIn) ||
		errors.Is(err, errEncryptedHistoryUnavailable) ||
		isMetaAccountError(err)
}

func (m *MetaClient) runEncryptedBackfill(ctx context.Context) {
	log := zerolog.Ctx(ctx)
	if !m.canBackfillEncrypted() {
		return
	}
	m.historyBackfillLock.Lock()
	if ctx.Err() != nil {
		m.historyBackfillLock.Unlock()
		return
	} else if m.LoginMeta.HistoryBackfillStart == 0 {
		m.LoginMeta.HistoryBackfillStart = time.Now().UnixMilli()
		if err := m.UserLogin.Save(ctx); err != nil {
			m.historyBackfillLock.Unlock()
			log.Err(err).Msg("Failed to save encrypted history backfill start")
			return
		}
	}
	start := time.UnixMilli(m.LoginMeta.HistoryBackfillStart)
	m.historyBackfillLock.Unlock()
	log.Info().Time("started_at", start).Msg("Starting encrypted history backfill")
	failures := make(map[networkid.PortalKey]int)
	retryDelay := EncryptedBackfillRetryDelay
	threadWaits := 0
	for {
		m.historyBackfillLock.Lock()
		portals, err := m.getEncryptedBackfillPortals(ctx, start, failures)
		if err != nil {
			m.historyBackfillLock.Unlock()
			log.Err(err).Msg("Failed to get chats for encrypted history backfill")
			return
		} else if m.Main.Bridge.Config.Backfill.Queue.Enabled {
			m.Main.Bridge.WakeupBackfillQueue()
			m.finishEncryptedBackfill(ctx, failures)
			return
		} else if len(portals) == 0 {
			if m.Main.Config.ThreadBackfill.BatchCount == 0 || m.LoginMeta.E2EEBackfillCompleted {
				m.finishEncryptedBackfill(ctx, failures)
				return
			}
			m.historyBackfillLock.Unlock()
			if threadWaits++; threadWaits > EncryptedBackfillMaxThreadWaits {
				log.Warn().Msg("Thread list sync didn't finish, pausing encrypted history backfill until next connect")
				return
			} else if !sleepCtx(ctx, EncryptedBackfillThreadWait) {
				return
			}
			continue
		}
		m.historyBackfillLock.Unlock()
		threadWaits = 0
		log.Debug().Int("chat_count", len(portals)).Msg("Backfilling next batch of encrypted chats")
		for _, portal := range portals {
			if !sleepCtx(ctx, EncryptedBackfillDelay+rand.N(EncryptedBackfillDelay)) {
				return
			}
			progressed, err := m.backfillEncryptedBatch(ctx, portal)
			switch {
			case ctx.Err() != nil:
				return
			case isHistoryAuthError(err):
				log.Warn().Err(err).Msg("Stopping encrypted history backfill")
				return
			case errors.Is(err, httpclient.ErrRateLimited):
				log.Warn().Err(err).Stringer("retry_in", retryDelay).Msg("Encrypted history backfill was rate limited")
				if !sleepCtx(ctx, retryDelay) {
					return
				}
				retryDelay = min(retryDelay*2, EncryptedBackfillMaxRetryDelay)
				continue
			case err == nil:
				retryDelay = EncryptedBackfillRetryDelay
			}
			if !progressed {
				failures[portal.PortalKey]++
				log.Warn().Err(err).
					Object("portal_key", portal.PortalKey).
					Int("failures", failures[portal.PortalKey]).
					Msg("Encrypted chat backfill didn't make progress")
			} else if err != nil {
				log.Warn().Err(err).Object("portal_key", portal.PortalKey).Msg("Encrypted chat backfill failed")
			}
		}
	}
}

func (m *MetaClient) finishEncryptedBackfill(ctx context.Context, failures map[networkid.PortalKey]int) {
	defer m.historyBackfillLock.Unlock()
	if ctx.Err() != nil {
		return
	}
	completed := true
	for _, count := range failures {
		if count >= EncryptedBackfillMaxFailures {
			completed = false
		}
	}
	m.LoginMeta.HistoryBackfillCompleted = completed
	if err := m.UserLogin.Save(ctx); err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to save encrypted history backfill state")
	}
	zerolog.Ctx(ctx).Info().Bool("completed", completed).Msg("Finished encrypted history backfill")
}

func (m *MetaClient) getEncryptedBackfillPortals(ctx context.Context, start time.Time, failures map[networkid.PortalKey]int) ([]*bridgev2.Portal, error) {
	userPortals, err := m.Main.Bridge.DB.UserPortal.GetAllForLogin(ctx, m.UserLogin.UserLogin)
	if err != nil {
		return nil, err
	}
	portals := make([]*bridgev2.Portal, 0)
	for _, userPortal := range userPortals {
		portal, err := m.Main.Bridge.GetExistingPortalByKey(ctx, userPortal.Portal)
		if err != nil {
			return nil, err
		} else if portal == nil || portal.MXID == "" || !portal.Metadata.(*metaid.PortalMetadata).ThreadType.IsWhatsApp() {
			continue
		} else if failures[portal.PortalKey] >= EncryptedBackfillMaxFailures {
			continue
		}
		task, err := m.Main.Bridge.DB.BackfillTask.GetNextForPortal(ctx, portal.PortalKey, true)
		if err != nil {
			return nil, err
		} else if task != nil && task.UserLoginID != "" && task.UserLoginID != m.UserLogin.ID {
			continue
		} else if task == nil || task.UserLoginID == "" || ((task.IsDone || task.QueueDone) && task.DispatchedAt.Before(start)) {
			if reopened, err := m.resetMessengerBackfill(ctx, portal.PortalKey); err != nil {
				return nil, err
			} else if !reopened {
				continue
			}
		} else if task.IsDone {
			continue
		} else if m.Main.Bridge.Config.Backfill.Queue.Enabled && task.NextDispatchMinTS.After(time.Now()) && task.NextDispatchMinTS.After(task.DispatchedAt.Add(database.UnfinishedBackfillBackoff)) {
			task.NextDispatchMinTS = time.Now()
			if err = m.Main.Bridge.DB.BackfillTask.Upsert(ctx, task); err != nil {
				return nil, err
			}
		}
		portals = append(portals, portal)
	}
	return portals, nil
}

func (m *MetaClient) backfillEncryptedBatch(ctx context.Context, portal *bridgev2.Portal) (bool, error) {
	before, err := m.Main.Bridge.DB.BackfillTask.GetNextForPortal(ctx, portal.PortalKey, false)
	if err != nil {
		return false, err
	} else if before == nil {
		return true, nil
	}
	done := make(chan error, 1)
	m.Main.Bridge.WakeupBackfillQueue(&bridgev2.ManualBackfill{
		Source:     m.UserLogin,
		Portal:     portal,
		RequestCtx: ctx,
		DoneCallback: func(err error) {
			select {
			case done <- err:
			default:
			}
		},
	})
	select {
	case err = <-done:
	case <-time.After(EncryptedBackfillBatchTimeout):
		err = errors.New("timed out waiting for backfill")
	case <-ctx.Done():
		return false, ctx.Err()
	}
	after, getErr := m.Main.Bridge.DB.BackfillTask.GetNextForPortal(ctx, portal.PortalKey, true)
	if getErr != nil {
		return false, errors.Join(err, getErr)
	}
	return after == nil || after.IsDone || after.Cursor != before.Cursor, err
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
		return m.fetchEncryptedHistory(ctx, params)
	}
	var cursor messengerHistoryCursor
	if params.Cursor != "" {
		if err := json.Unmarshal([]byte(params.Cursor), &cursor); err != nil {
			return nil, fmt.Errorf("invalid Messenger history cursor: %w", err)
		}
	}
	openThreadID, err := m.Main.DB.GetOpenThreadKey(ctx, m.UserLogin.ID, metaid.ParseFBPortalID(params.Portal.ID))
	if err != nil {
		return nil, err
	}
	if cursor.OpenThreadID != 0 {
		if cursor.OpenThreadID != openThreadID {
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
	if !params.Forward {
		if params.Cursor != "" {
			var err error
			timestamp, err = strconv.ParseInt(string(params.Cursor), 10, 64)
			if err != nil {
				return nil, fmt.Errorf("invalid Messenger history cursor: %w", err)
			}
		}
		if params.AnchorMessage != nil {
			timestamp = min(timestamp, params.AnchorMessage.Timestamp.UnixMilli())
		}
	}
	chat := params.Portal.Metadata.(*metaid.PortalMetadata).JID(params.Portal.ID)
	page, err := m.Client.GetSecureHistoryClient().FetchMessages(ctx, device, chat.User, true, timestamp, params.Count)
	if err != nil {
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
	messages := page.Decrypt(ctx, device, chat.User, metaid.ParseUserLoginID(m.UserLogin.ID), chat.Server == waTypes.GroupServer)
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
	slices.SortFunc(response.Messages, func(a, b *bridgev2.BackfillMessage) int {
		return cmp.Or(a.Timestamp.Compare(b.Timestamp), cmp.Compare(a.ID, b.ID))
	})
	if (params.Forward || params.AnchorMessage == nil) && len(response.Messages) > 0 {
		readState, _ := m.historyReadStates.Get(metaid.ParseFBPortalID(params.Portal.ID))
		response.MarkRead = readState.lastActivity > 0 && readState.readWatermark >= max(readState.lastActivity, newestTimestamp)
		if !response.MarkRead && readState.readWatermark > 0 {
			response.ReadUpTo = time.UnixMilli(readState.readWatermark)
		}
	}
	return response, nil
}
