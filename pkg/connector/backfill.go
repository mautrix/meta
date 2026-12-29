package connector

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"go.mau.fi/mautrix-meta/pkg/messagix/methods"
	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/metaid"
)

var _ bridgev2.BackfillingNetworkAPI = (*MetaClient)(nil)

var MaxBackfillReRequests = 1
var ErrorOnBackfillTimeout = true
var BackfillTimeout = 30 * time.Second
var BackfillForwardTimeout = 15 * time.Second
var BackfillBackgroundTimeout = 8 * time.Second

type forwardBackfillBundle struct {
	upsert       *table.UpsertMessages
	lastActivity int64
}

type BackfillCollector struct {
	*table.UpsertMessages
	MaxMessages int
	Forward     bool
	Anchor      *database.Message
	Done        func()
	Progress    chan struct{}
}

var globalUpsertCounter atomic.Int64

func (m *MetaClient) handleUpsertMessages(tk handlerParams, upsert *table.UpsertMessages) bridgev2.RemoteEvent {
	upsertID := globalUpsertCounter.Add(1)
	log := m.UserLogin.Log.With().
		Str("action", "handle meta upsert").
		Int64("thread_key", tk.ID).
		Int64("thread_type", int64(tk.Type)).
		Int64("global_upsert_counter", upsertID).
		Logger()
	ctx := log.WithContext(tk.ctx)
	m.backfillLock.Lock()
	defer m.backfillLock.Unlock()
	log.Info().
		Int64("min_timestamp_ms", upsert.Range.MinTimestampMs).
		Str("min_message_id", upsert.Range.MinMessageId).
		Int64("max_timestamp_ms", upsert.Range.MaxTimestampMs).
		Str("max_message_id", upsert.Range.MaxMessageId).
		Bool("has_more_before", upsert.Range.HasMoreBefore).
		Bool("has_more_after", upsert.Range.HasMoreAfter).
		Int("message_count", len(upsert.Messages)).
		Msg("Received upsert messages")
	if collector, ok := m.backfillCollectors[upsert.GetThreadKey()]; ok {
		if collector.UpsertMessages != nil && upsert.Range.MaxTimestampMsTemplate > collector.Range.MinTimestampMs {
			log.Warn().
				Int64("prev_min_timestamp_ms", collector.Range.MinTimestampMs).
				Msg("Ignoring unexpected upsert messages while collecting history")
			return nil
		}
		if collector.MaxMessages > 0 {
			collector.MaxMessages = max(collector.MaxMessages-len(upsert.Messages), 0)
		}
		collector.UpsertMessages = collector.UpsertMessages.Join(upsert)
		messageLimitReached := collector.MaxMessages == 0
		endOfChatReached := !upsert.Range.HasMoreBefore
		noNextCursor := collector.Range.MinMessageId == ""
		existingMessagesReached := collector.Forward && collector.Anchor != nil && collector.Range.MinTimestampMs <= collector.Anchor.Timestamp.UnixMilli()
		logEvt := log.Debug().
			Bool("message_limit_reached", messageLimitReached).
			Bool("end_of_chat_reached", endOfChatReached).
			Bool("existing_messages_reached", existingMessagesReached)
		if !messageLimitReached && !endOfChatReached && !noNextCursor && !existingMessagesReached {
			logEvt.Msg("Requesting more history as collector still has room")
			if collector.Progress != nil {
				select {
				case collector.Progress <- struct{}{}:
				default:
				}
			} else {
				go m.requestMoreHistory(ctx, upsert.GetThreadKey(), collector.Range.MinTimestampMs, collector.Range.MinMessageId)
			}
			return nil
		}
		logEvt.Msg("Processing collected history now")
		delete(m.backfillCollectors, upsert.GetThreadKey())
		collector.Done()
		return nil
	} else if tk.Sync != nil {
		// The thread is already being resynced, attach the backfill to the existing resync
		tk.Sync.Backfill = upsert
		tk.Sync.UpsertID = upsertID
		return nil
	} else {
		// Random upsert request, send a standalone event
		return &FBChatResync{
			PortalKey: tk.Portal,
			Backfill:  upsert,
			UpsertID:  upsertID,
			m:         m,

			UncertainReceiver: tk.IsUncertainReceiver(),
		}
	}
}

func (m *MetaClient) handleUpdateExistingMessageRange(tk handlerParams, rng *table.LSUpdateExistingMessageRange) bridgev2.RemoteEvent {
	m.backfillLock.Lock()
	defer m.backfillLock.Unlock()
	logEvt := m.UserLogin.Log.Info().
		Str("action", "handle meta existing range").
		Int64("thread_key", tk.ID).
		Int64("thread_type", int64(tk.Type)).
		Int("global_upsert_counter", int(globalUpsertCounter.Add(1))).
		Int64("timestamp_ms", rng.TimestampMS).
		Bool("bool2", rng.UnknownBool2).
		Bool("bool3", rng.UnknownBool3)
	if collector, ok := m.backfillCollectors[rng.ThreadKey]; !ok {
		logEvt.Msg("Ignoring update existing message range command with no backfill collector")
	} else if collector.UpsertMessages == nil {
		logEvt.Msg("Ignoring range update before initial history range")
	} else if collector.Range.MinTimestampMs != rng.TimestampMS {
		logEvt.Int64("prev_timestamp_ms", collector.Range.MinTimestampMs).
			Msg("Ignoring update existing message range command with different timestamp")
	} else {
		if len(collector.Messages) == 0 {
			logEvt.Msg("Update existing range marked backfill as done, no messages found")
			collector.Range.HasMoreBefore = false
		} else {
			logEvt.Msg("Update existing range marked backfill as done, processing collected history now")
			if rng.UnknownBool2 && !rng.UnknownBool3 {
				collector.Range.HasMoreBefore = false
			} else {
				collector.Range.HasMoreAfter = false
			}
		}
		collector.Done()
		delete(m.backfillCollectors, rng.ThreadKey)
	}
	return nil
}

func (m *MetaClient) requestMoreHistory(ctx context.Context, threadID, minTimestampMS int64, minMessageID string) bool {
	var task socket.Task = &socket.FetchMessagesTask{
		ThreadKey:            threadID,
		Direction:            0,
		ReferenceTimestampMs: minTimestampMS,
		ReferenceMessageId:   minMessageID,
		SyncGroup:            1,
		Cursor:               m.Client.GetCursor(1),
	}
	if minMessageID == "" {
		task = &socket.CreateThreadTask{ThreadFBID: threadID, SyncGroup: 1}
	}
	resp, err := m.Client.ExecuteTasks(ctx, task)
	zerolog.Ctx(ctx).Trace().
		Int64("thread_id", threadID).
		Any("resp_data", resp).
		Msg("Response data for fetching messages")
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Int64("thread_id", threadID).Msg("Failed to request more history")
		return false
	} else {
		zerolog.Ctx(ctx).Debug().
			Int64("thread_id", threadID).
			Int64("min_timestamp_ms", minTimestampMS).
			Str("min_message_id", minMessageID).
			Strs("response_table_fields", resp.NonNilFields()).
			Msg("Requested more history")
		return true
	}
}

func (m *MetaClient) addBackfillCollector(threadID int64, collector *BackfillCollector) bool {
	m.backfillLock.Lock()
	defer m.backfillLock.Unlock()
	_, ok := m.backfillCollectors[threadID]
	if ok {
		return false
	}
	m.backfillCollectors[threadID] = collector
	return true
}

func (m *MetaClient) removeBackfillCollector(threadID int64, collector *BackfillCollector) {
	m.backfillLock.Lock()
	defer m.backfillLock.Unlock()
	existing, ok := m.backfillCollectors[threadID]
	if ok && existing == collector {
		delete(m.backfillCollectors, threadID)
	}
}

func (m *MetaClient) getBackfilledActivity(threadID int64) int64 {
	if m == nil || threadID == 0 {
		return 0
	}
	m.backfillLock.Lock()
	defer m.backfillLock.Unlock()
	return m.backfilledActivity[threadID]
}

func (m *MetaClient) markBackfilledActivity(threadID, ts int64) {
	if m == nil || threadID == 0 || ts == 0 {
		return
	}
	m.backfillLock.Lock()
	defer m.backfillLock.Unlock()
	if m.backfilledActivity == nil {
		m.backfilledActivity = make(map[int64]int64)
	}
	if ts > m.backfilledActivity[threadID] {
		m.backfilledActivity[threadID] = ts
	}
}

var errBackfillCollectorExists = errors.New("backfill collector already exists")

func (m *MetaClient) FetchMessages(ctx context.Context, params bridgev2.FetchMessagesParams) (resp *bridgev2.FetchMessagesResponse, err error) {
	if m.Client == nil {
		return nil, bridgev2.ErrNotLoggedIn
	}
	threadID := metaid.ParseFBPortalID(params.Portal.ID)
	defer func() {
		if err == nil || !params.Forward || errors.Is(err, errBackfillCollectorExists) || m.Client == nil {
			return
		}
		var failedTS int64
		switch b := params.BundledData.(type) {
		case *forwardBackfillBundle:
			failedTS = b.lastActivity
			if failedTS == 0 && b.upsert != nil && b.upsert.Range != nil {
				failedTS = b.upsert.Range.MaxTimestampMs
			}
		case *table.UpsertMessages:
			if b != nil && b.Range != nil {
				failedTS = b.Range.MaxTimestampMs
			}
		}
		var anchorTS int64
		if params.AnchorMessage != nil {
			anchorTS = params.AnchorMessage.Timestamp.UnixMilli()
		}
		m.Client.RevertMailboxResnapshotActivity(threadID, failedTS, anchorTS)
	}()
	if params.Portal.Metadata.(*metaid.PortalMetadata).ThreadType.IsWhatsApp() {
		return m.fetchMixedHistory(ctx, params)
	}
	return m.fetchFacebookHistory(ctx, params, threadID, nil)
}

func (m *MetaClient) fetchFacebookHistory(ctx context.Context, params bridgev2.FetchMessagesParams, threadID int64, cursor *messengerHistoryCursor) (*bridgev2.FetchMessagesResponse, error) {
	if threadID == 0 {
		return nil, fmt.Errorf("invalid thread ID")
	}
	if params.ThreadRoot != "" {
		return nil, nil
	}
	var upsert *table.UpsertMessages
	var activityTarget int64
	switch b := params.BundledData.(type) {
	case *forwardBackfillBundle:
		upsert = b.upsert
		activityTarget = b.lastActivity
	case *table.UpsertMessages:
		upsert = b
	}
	hasActivityTarget := upsert == nil && activityTarget != 0
	if params.Forward && upsert == nil && (!hasActivityTarget || params.AnchorMessage == nil) {
		zerolog.Ctx(ctx).Debug().Msg("Ignoring forward backfill without bundled data")
		return nil, nil
	}
	needsFetch := true
	if upsert != nil {
		if !upsert.Range.HasMoreBefore || len(upsert.Messages) >= params.Count {
			needsFetch = false
		} else if params.Forward && params.AnchorMessage != nil && upsert.Range.MinTimestampMs <= params.AnchorMessage.Timestamp.UnixMilli() {
			// Shortcut: bundled data min TS <= anchor TS, meaning we have everything
			zerolog.Ctx(ctx).Debug().
				Int64("bundled_min_ts", upsert.Range.MinTimestampMs).
				Int64("anchor_ts", params.AnchorMessage.Timestamp.UnixMilli()).
				Msg("Forward backfill has all messages already")
			needsFetch = false
		}
	}
	if needsFetch {
		var reqID string
		var reqTS int64
		var anchorID metaid.ParsedFBMessageID
		var anchorIsFB bool
		if params.AnchorMessage != nil {
			anchorID, anchorIsFB = metaid.ParseMessageID(params.AnchorMessage.ID).(metaid.ParsedFBMessageID)
		}
		if upsert != nil {
			reqID = upsert.Range.MinMessageId
			reqTS = upsert.Range.MinTimestampMs
		} else if !params.Forward || !hasActivityTarget {
			if cursor != nil && cursor.MessageID != "" {
				reqID = cursor.MessageID
				reqTS = cursor.Timestamp
			} else if anchorIsFB {
				reqID = anchorID.ID
				reqTS = params.AnchorMessage.Timestamp.UnixMilli()
			} else if cursor != nil {
				reqTS = cursor.Timestamp
			} else if params.AnchorMessage != nil {
				zerolog.Ctx(ctx).Warn().Msg("Can't backfill with non-FB message ID")
				return nil, nil
			} else {
				zerolog.Ctx(ctx).Warn().Msg("Can't backfill chat with no messages")
				return nil, nil
			}
		}
		if upsert == nil && reqID != "" {
			upsert = &table.UpsertMessages{
				Range: &table.LSInsertNewMessageRange{
					ThreadKey:              threadID,
					MinTimestampMsTemplate: reqTS,
					MaxTimestampMsTemplate: reqTS,
					MinMessageId:           reqID,
					MaxMessageId:           reqID,
					MinTimestampMs:         reqTS,
					MaxTimestampMs:         reqTS,
					HasMoreBefore:          true,
					HasMoreAfter:           true,
				},
			}
		}
		remaining := params.Count
		if upsert != nil && remaining > 0 {
			remaining = max(remaining-len(upsert.Messages), 0)
		}
		doneCh := make(chan struct{})
		progressCh := make(chan struct{}, 1)
		collector := &BackfillCollector{
			UpsertMessages: upsert,
			MaxMessages:    remaining,
			Forward:        params.Forward,
			Anchor:         params.AnchorMessage,
			Done: sync.OnceFunc(func() {
				close(doneCh)
			}),
			Progress: progressCh,
		}
		if !m.addBackfillCollector(threadID, collector) {
			return nil, fmt.Errorf("%w for thread %d", errBackfillCollectorExists, threadID)
		}
		defer m.removeBackfillCollector(threadID, collector)
		timeout := BackfillTimeout
		if params.Forward && m.Main.Bridge.Config.PortalEventBuffer == 0 {
			timeout = BackfillForwardTimeout
		}
		if m.Main.Bridge.Background {
			timeout = BackfillBackgroundTimeout
		}
		deadline := time.NewTimer(timeout)
		defer deadline.Stop()
		retryTimer := time.NewTimer(5 * time.Second)
		defer retryTimer.Stop()
		// Finally kick off history request, we'll keep retrying this if we timeout
		if !m.requestMoreHistory(ctx, threadID, reqTS, reqID) {
			return nil, fmt.Errorf("failed to request more history for thread %d", threadID)
		}
		timeouts := 0
	Loop:
		for {
			select {
			case <-doneCh:
				break Loop
			case <-progressCh:
				m.backfillLock.Lock()
				stillCollecting := m.backfillCollectors[threadID] == collector
				var nextTS int64
				var nextID string
				hasRange := collector.UpsertMessages != nil
				if hasRange {
					nextTS = collector.Range.MinTimestampMs
					nextID = collector.Range.MinMessageId
				}
				m.backfillLock.Unlock()
				if !stillCollecting {
					break Loop
				}
				if !hasRange || (nextTS == reqTS && nextID == reqID) {
					continue
				}
				reqTS, reqID = nextTS, nextID
				timeouts = 0
				if !retryTimer.Stop() {
					select {
					case <-retryTimer.C:
					default:
					}
				}
				retryTimer.Reset(5 * time.Second)
				if !m.requestMoreHistory(ctx, threadID, reqTS, reqID) {
					return nil, fmt.Errorf("failed to request more history for thread %d", threadID)
				}
			case <-deadline.C:
				zerolog.Ctx(ctx).Error().
					Int64("thread_type", int64(params.Portal.Metadata.(*metaid.PortalMetadata).ThreadType)).
					Int64("reference_timestamp_ms", reqTS).
					Int("re_requests", min(timeouts, MaxBackfillReRequests)).
					Msg("Waiting for backfill collector timed out")
				if ErrorOnBackfillTimeout {
					return nil, fmt.Errorf("failed to backfill history")
				}
				break Loop
			case <-retryTimer.C:
				// No response? Let's re-request that history again
				if timeouts < MaxBackfillReRequests {
					if !m.requestMoreHistory(ctx, threadID, reqTS, reqID) {
						return nil, fmt.Errorf("failed to request more history for thread %d", threadID)
					}
					timeouts++
					if timeouts < MaxBackfillReRequests {
						retryTimer.Reset(5 * time.Second)
					}
				}
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		m.backfillLock.Lock()
		if existing, ok := m.backfillCollectors[threadID]; ok && existing == collector {
			delete(m.backfillCollectors, threadID)
		}
		upsert = collector.UpsertMessages
		m.backfillLock.Unlock()
	}
	if upsert == nil {
		return nil, fmt.Errorf("missing history range for thread %d", threadID)
	}
	if cursor != nil {
		if upsert.Range.HasMoreBefore && (upsert.Range.MinMessageId == "" || (cursor.MessageID != "" &&
			(upsert.Range.MinTimestampMs > cursor.Timestamp || upsert.Range.MinMessageId == cursor.MessageID))) {
			return nil, fmt.Errorf("history cursor did not move backwards")
		}
	}
	response, err := m.wrapBackfillEvents(ctx, params.Portal, upsert, params.AnchorMessage, params.Forward)
	if err != nil {
		return nil, err
	}
	if hasActivityTarget {
		origCallback := response.CompleteCallback
		response.CompleteCallback = func() {
			m.markBackfilledActivity(threadID, activityTarget)
			if origCallback != nil {
				origCallback()
			}
		}
	}
	if cursor != nil {
		cursor.Timestamp = upsert.Range.MinTimestampMs
		cursor.MessageID = upsert.Range.MinMessageId
		encoded, err := json.Marshal(cursor)
		if err != nil {
			return nil, err
		}
		response.Cursor = networkid.PaginationCursor(encoded)
	}
	return response, nil
}

func (m *MetaClient) wrapBackfillEvents(ctx context.Context, portal *bridgev2.Portal, upsert *table.UpsertMessages, anchor *database.Message, forward bool) (*bridgev2.FetchMessagesResponse, error) {
	// The messages are probably already sorted in reverse order (newest to oldest). We want to sort them again to be safe,
	// but reverse first to make the sorting algorithm's job easier if it's already sorted.
	slices.Reverse(upsert.Messages)
	slices.SortFunc(upsert.Messages, func(a, b *table.WrappedMessage) int {
		key := cmp.Compare(a.PrimarySortKey, b.PrimarySortKey)
		if key == 0 {
			key = cmp.Compare(a.SecondarySortKey, b.SecondarySortKey)
		}
		if key == 0 {
			key = cmp.Compare(a.MessageId, b.MessageId)
		}
		if key == 0 {
			key = cmp.Compare(a.PollEventType, b.PollEventType)
		}
		return key
	})
	upsert.Messages = slices.CompactFunc(upsert.Messages, func(a, b *table.WrappedMessage) bool {
		if a.MessageId == b.MessageId && a.PollEventType == b.PollEventType {
			zerolog.Ctx(ctx).Debug().
				Str("message_id", a.MessageId).
				Bool("attachment_counts_match", len(a.XMAAttachments) == len(b.XMAAttachments) && len(a.BlobAttachments) == len(b.BlobAttachments) && len(a.Stickers) == len(b.Stickers)).
				Msg("Backfill batch contained duplicate message")
			return true
		}
		return false
	})
	if anchor != nil {
		if forward {
			upsert.Messages = slices.DeleteFunc(upsert.Messages, func(message *table.WrappedMessage) bool {
				return message.TimestampMs <= anchor.Timestamp.UnixMilli()
			})
		} else {
			upsert.Messages = slices.DeleteFunc(upsert.Messages, func(message *table.WrappedMessage) bool {
				return message.TimestampMs >= anchor.Timestamp.UnixMilli()
			})
		}
	}
	wrappedMessages := make([]*bridgev2.BackfillMessage, 0, len(upsert.Messages))
	var deferredPollVotes []*table.WrappedMessage
	for _, msg := range upsert.Messages {
		m.handleSubthread(ctx, msg)
		log := zerolog.Ctx(ctx).With().Str("message_id", msg.MessageId).Logger()
		ctx := log.WithContext(ctx)
		sender := m.makeEventSender(msg.SenderId)
		intent, ok := portal.GetIntentFor(ctx, sender, m.UserLogin, bridgev2.RemoteEventBackfill)
		if !ok {
			continue
		}
		parsedTS, err := methods.ParseMessageID(msg.MessageId)
		if err != nil {
			log.Warn().Err(err).Msg("Failed to parse message ID in backfill")
		} else if parsedTS != msg.TimestampMs {
			log.Warn().
				Int64("parsed_ts", parsedTS).
				Int64("timestamp_ms", msg.TimestampMs).
				Msg("Message ID timestamp mismatch in backfill")
		}
		msgID := metaid.MakeFBMessageID(msg.MessageId)
		converted, err := m.Main.MsgConv.ToMatrix(ctx, portal, m.Client, m.UserLogin, intent, msgID, msg)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			} else if !errors.Is(err, bridgev2.ErrIgnoringRemoteEvent) {
				log.Warn().Err(err).Msg("Failed to convert backfill message")
			} else if msg.PollEventType == table.PollEventVote {
				deferredPollVotes = append(deferredPollVotes, msg)
			}
			continue
		}
		wrapped := &bridgev2.BackfillMessage{
			ConvertedMessage: converted,
			Sender:           sender,
			ID:               msgID,
			Timestamp:        time.UnixMilli(msg.TimestampMs),
			Reactions:        make([]*bridgev2.BackfillReaction, len(msg.Reactions)),
			StreamOrder:      msg.TimestampMs,

			//ShouldBackfillThread: msg.SubthreadKey != 0,
		}
		for j, reaction := range msg.Reactions {
			wrapped.Reactions[j] = &bridgev2.BackfillReaction{
				Timestamp: time.UnixMilli(reaction.TimestampMs),
				Sender:    m.makeEventSender(reaction.ActorId),
				Emoji:     reaction.Reaction,
			}
		}
		wrappedMessages = append(wrappedMessages, wrapped)
	}
	return &bridgev2.FetchMessagesResponse{
		Messages: wrappedMessages,
		HasMore:  upsert.Range.HasMoreBefore,
		MarkRead: upsert.MarkRead,
		CompleteCallback: func() {
			go func() {
				ctx := context.WithoutCancel(ctx)
				for _, msg := range upsert.Messages {
					evt := &FBMessageEvent{WrappedMessage: msg, portalKey: portal.PortalKey, m: m}
					if msg.PollEventType == table.PollEventCreate {
						evt.PostHandle(ctx, portal)
					} else if msg.PollEventType == table.PollEventAddOption {
						m.UserLogin.QueueRemoteEvent(evt)
					}
				}
				for _, msg := range deferredPollVotes {
					evt := &FBMessageEvent{WrappedMessage: msg, portalKey: portal.PortalKey, m: m}
					evt.fetchPollForVote(ctx, portal)
				}
			}()
		},
	}, nil
}
