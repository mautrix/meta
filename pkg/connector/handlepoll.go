package connector

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/exmaps"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"go.mau.fi/mautrix-meta/pkg/msgconv"
)

var _ bridgev2.PollHandlingNetworkAPI = (*MetaClient)(nil)

const (
	pollEchoFallbackDelay = 2 * time.Second
	pollEchoMaxRetryDelay = 8 * time.Second
	pollEchoClockSkew     = 15 * time.Second
)

type pendingPollSend struct {
	portal     networkid.PortalKey
	threadID   int64
	pollID     int64
	question   string
	options    []string
	previous   []int64
	previousTS int64
	selections []int64
	minTS      int64
	result     chan *table.WrappedMessage
	claimed    atomic.Bool

	mu       sync.Mutex
	upserts  []*table.WrappedMessage
	pollData []*table.PollData
	wake     chan struct{}
}

func pollOptionsMatch(got []table.PollOption, want []string) bool {
	if len(got) < len(want) {
		return false
	}
	for i, text := range want {
		if got[i].Text != text {
			return false
		}
	}
	return true
}

func (m *MetaClient) handlePendingPoll(msg *table.WrappedMessage) bool {
	pending := m.pendingPoll.Load()
	if pending == nil || msg.IsUpsert || msg.SenderId != metaid.ParseUserLoginID(m.UserLogin.ID) ||
		msg.ThreadKey != pending.threadID || msg.MessageId == "" {
		return false
	}
	if pending.pollID == 0 {
		if msg.PollEventType != table.PollEventCreate || msg.PollQuestion != pending.question || len(msg.PollOptions) != len(pending.options) {
			return false
		}
		for i, option := range msg.PollOptions {
			if option.Text != pending.options[i] {
				return false
			}
		}
	} else {
		if msg.PollEventType != table.PollEventVote || msg.PollID != pending.pollID || len(msg.PollVotes)+len(msg.PollRemovals) == 0 {
			return false
		}
		selection, err := msgconv.ApplyPollVote(msg, pending.previous)
		if err != nil || !slices.Equal(selection, pending.selections) {
			return false
		}
	}
	if !pending.claimed.CompareAndSwap(false, true) {
		return false
	}
	pending.result <- msg
	return true
}

func (m *MetaClient) handlePendingPollUpserts(upsert map[int64]*table.UpsertMessages) {
	pending := m.pendingPoll.Load()
	if pending == nil || pending.claimed.Load() {
		return
	}
	chatUpsert := upsert[pending.threadID]
	if chatUpsert == nil {
		return
	}
	actorID := metaid.ParseUserLoginID(m.UserLogin.ID)
	var matched []*table.WrappedMessage
	for _, msg := range chatUpsert.Messages {
		if !msg.IsUpsert || msg.SenderId != actorID || msg.ThreadKey != pending.threadID ||
			msg.MessageId == "" || msg.PollID == 0 || msg.TimestampMs < pending.minTS {
			continue
		}
		if pending.pollID == 0 {
			if msg.PollEventType != table.PollEventCreate || msg.PollQuestion != pending.question {
				continue
			}
		} else {
			if msg.PollEventType != table.PollEventVote || msg.PollID != pending.pollID {
				continue
			}
			if pending.previousTS > 0 {
				minVoteTS := pending.previousTS + 1
				if pending.previousTS%1000 == 0 {
					minVoteTS = pending.previousTS + 1000
				}
				if msg.TimestampMs < minVoteTS {
					continue
				}
			}
		}
		matched = append(matched, msg)
	}
	if len(matched) == 0 {
		return
	}
	pending.mu.Lock()
	pending.upserts = append(pending.upserts, matched...)
	pending.mu.Unlock()
	select {
	case pending.wake <- struct{}{}:
	default:
	}
}

func (m *MetaClient) handlePendingPollData(data *table.PollData) {
	pending := m.pendingPoll.Load()
	if pending == nil || pending.claimed.Load() {
		return
	}
	if pending.pollID != 0 && data.PollID != pending.pollID {
		return
	}
	pending.mu.Lock()
	pending.pollData = append(pending.pollData, data)
	pending.mu.Unlock()
	select {
	case pending.wake <- struct{}{}:
	default:
	}
}

func (m *MetaClient) waitForPollEcho(ctx context.Context, pending *pendingPollSend) (*table.WrappedMessage, error) {
	actorID := metaid.ParseUserLoginID(m.UserLogin.ID)
	candidates := make(map[int64]*table.WrappedMessage)
	rejectedPolls := make(exmaps.Set[int64])
	var queriedPollID int64
	var latestVoteData *table.PollData
	var threadInFlight, pollInFlight atomic.Bool

	probeCtx, probeCancel := context.WithCancel(ctx)
	defer probeCancel()

	requestThread := func() {
		if !threadInFlight.CompareAndSwap(false, true) {
			return
		}
		go func() {
			defer threadInFlight.Store(false)
			client := m.Client
			if client == nil {
				return
			}
			if _, err := client.ExecuteTasks(probeCtx, &socket.CreateThreadTask{
				ThreadFBID: pending.threadID,
				SyncGroup:  1,
			}); err != nil && probeCtx.Err() == nil {
				zerolog.Ctx(ctx).Debug().Err(err).Int64("thread_id", pending.threadID).Msg("Failed to fetch thread for pending poll")
			}
		}()
	}

	requestPollData := func(pollID int64) {
		if !pollInFlight.CompareAndSwap(false, true) {
			return
		}
		queriedPollID = pollID
		go func() {
			defer func() {
				pollInFlight.Store(false)
				select {
				case pending.wake <- struct{}{}:
				default:
				}
			}()
			client := m.Client
			if client == nil {
				return
			}
			if _, err := client.ExecuteTasks(probeCtx, &socket.PollPointQueryTask{
				ThreadKey: pending.threadID,
				PollID:    pollID,
				SyncGroup: 1,
			}); err != nil && probeCtx.Err() == nil {
				zerolog.Ctx(ctx).Debug().Err(err).Int64("poll_id", pollID).Msg("Failed to fetch poll details for pending poll")
			}
		}()
	}

	newestCandidate := func() *table.WrappedMessage {
		var best *table.WrappedMessage
		for _, msg := range candidates {
			if best == nil || msg.TimestampMs > best.TimestampMs ||
				(msg.TimestampMs == best.TimestampMs && msg.MessageId > best.MessageId) {
				best = msg
			}
		}
		return best
	}

	processPending := func() *table.WrappedMessage {
		pending.mu.Lock()
		upserts := pending.upserts
		pending.upserts = nil
		pollData := pending.pollData
		pending.pollData = nil
		pending.mu.Unlock()

		slices.SortFunc(upserts, func(a, b *table.WrappedMessage) int {
			if c := cmp.Compare(b.TimestampMs, a.TimestampMs); c != 0 {
				return c
			}
			return cmp.Compare(b.MessageId, a.MessageId)
		})
		for _, msg := range upserts {
			if rejectedPolls.Has(msg.PollID) {
				continue
			}
			existing, err := m.Main.Bridge.DB.Message.GetFirstPartByID(ctx, pending.portal.Receiver, metaid.MakeFBMessageID(msg.MessageId))
			if err != nil {
				zerolog.Ctx(ctx).Debug().Err(err).Str("message_id", msg.MessageId).Msg("Failed to check existing message for pending poll")
				continue
			} else if existing != nil {
				continue
			}
			if pending.pollID == 0 {
				existingPollMsg, err := m.Main.DB.GetPollMessageID(ctx, pending.portal, msg.PollID)
				if err != nil {
					zerolog.Ctx(ctx).Debug().Err(err).Int64("poll_id", msg.PollID).Msg("Failed to check existing poll for pending poll")
					continue
				} else if existingPollMsg != "" {
					rejectedPolls.Add(msg.PollID)
					continue
				}
				if msg.PollOptionsComplete {
					if pollOptionsMatch(msg.PollOptions, pending.options) {
						return msg
					}
					rejectedPolls.Add(msg.PollID)
					continue
				}
			}
			if prev := candidates[msg.PollID]; prev == nil || msg.TimestampMs > prev.TimestampMs {
				candidates[msg.PollID] = msg
			}
		}

		for _, data := range pollData {
			if pending.pollID == 0 {
				candidate := candidates[data.PollID]
				if candidate == nil {
					continue
				}
				if pollOptionsMatch(data.Options, pending.options) {
					matched := *candidate
					matched.PollOptions = slices.Clone(data.Options)
					matched.PollOptionsComplete = true
					return &matched
				}
				rejectedPolls.Add(data.PollID)
				delete(candidates, data.PollID)
				if queriedPollID == data.PollID {
					queriedPollID = 0
				}
			} else if data.PollID == pending.pollID {
				latestVoteData = data
			}
		}

		best := newestCandidate()
		if best == nil {
			return nil
		}
		if pending.pollID != 0 && latestVoteData != nil &&
			slices.Equal(latestVoteData.Votes[actorID], pending.selections) &&
			best.TimestampMs/1000*1000 >= latestVoteData.VoteTimestamps[actorID] {
			return best
		}
		if queriedPollID != best.PollID {
			requestPollData(best.PollID)
		}
		return nil
	}

	retryDelay := pollEchoFallbackDelay
	fallbackTimer := time.NewTimer(retryDelay)
	defer fallbackTimer.Stop()

	for {
		if matched := processPending(); matched != nil {
			if pending.claimed.CompareAndSwap(false, true) {
				return matched, nil
			}
			return <-pending.result, nil
		}
		select {
		case result := <-pending.result:
			return result, nil
		case <-pending.wake:
		case <-fallbackTimer.C:
			queriedPollID = 0
			requestThread()
			if best := newestCandidate(); best != nil {
				requestPollData(best.PollID)
			}
			retryDelay = min(retryDelay*2, pollEchoMaxRetryDelay)
			fallbackTimer.Reset(retryDelay)
		case <-ctx.Done():
			return nil, fmt.Errorf("poll was acknowledged, but its message was not received: %w", ctx.Err())
		}
	}
}

func (m *MetaClient) sendPollTask(ctx context.Context, pending *pendingPollSend, task socket.Task) (*table.WrappedMessage, error) {
	if err := m.Client.WaitUntilCanSendMessages(ctx, 15*time.Second); err != nil {
		return nil, wrapMetaError(err)
	}
	pending.minTS = time.Now().Add(-pollEchoClockSkew).UnixMilli()
	pending.result = make(chan *table.WrappedMessage, 1)
	pending.wake = make(chan struct{}, 1)
	m.pendingPoll.Store(pending)
	defer m.pendingPoll.CompareAndSwap(pending, nil)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	resp, err := m.Client.ExecuteTasks(ctx, task)
	select {
	case result := <-pending.result:
		return result, nil
	default:
	}
	if err == nil && resp != nil {
		switch {
		case len(resp.LSHandleFailedTask) > 0:
			err = fmt.Errorf("%w: %s", ErrServerRejectedMessage, resp.LSHandleFailedTask[0].Message)
		case len(resp.LSMarkOptimisticMessageFailed) > 0:
			err = fmt.Errorf("%w: %s", ErrServerRejectedMessage, resp.LSMarkOptimisticMessageFailed[0].Message)
		case len(resp.LSIssueNewError) > 0:
			err = fmt.Errorf("%w: %s", ErrServerRejectedMessage, resp.LSIssueNewError[0].ErrorMessage)
		default:
			for _, completion := range resp.LSMailboxTaskCompletionApiOnTaskCompletion {
				if !completion.Success {
					err = ErrServerRejectedMessage
					break
				}
			}
		}
	}
	if err == nil {
		var result *table.WrappedMessage
		result, err = m.waitForPollEcho(ctx, pending)
		if err == nil {
			return result, nil
		}
	}
	if !pending.claimed.CompareAndSwap(false, true) {
		return <-pending.result, nil
	}
	return nil, err
}

func (m *MetaClient) checkPollConnection() error {
	if m.LoginMeta.Cookies == nil {
		return bridgev2.ErrNotLoggedIn
	} else if !m.connectWaiter.WaitTimeout(ConnectWaitTimeout) {
		return ErrNotConnected
	}
	return nil
}

func pollMessageResponse(msg *table.WrappedMessage, metadata *metaid.MessageMetadata) *bridgev2.MatrixMessageResponse {
	return &bridgev2.MatrixMessageResponse{
		DB: &database.Message{
			ID:        metaid.MakeFBMessageID(msg.MessageId),
			SenderID:  metaid.MakeUserID(msg.SenderId),
			Timestamp: time.UnixMilli(msg.TimestampMs),
			Metadata:  metadata,
		},
		StreamOrder: msg.TimestampMs,
	}
}

func (m *MetaClient) HandleMatrixPollStart(ctx context.Context, msg *bridgev2.MatrixPollStart) (*bridgev2.MatrixMessageResponse, error) {
	if err := m.checkPollConnection(); err != nil {
		return nil, err
	}
	task, err := m.Main.MsgConv.PollStartToMeta(msg)
	if err != nil {
		return nil, err
	}
	m.pollSendLock.Lock()
	defer m.pollSendLock.Unlock()
	result, err := m.sendPollTask(ctx, &pendingPollSend{
		portal:   msg.Portal.PortalKey,
		threadID: task.ThreadKey,
		question: task.QuestionText,
		options:  task.Options,
	}, task)
	if err != nil {
		return nil, err
	}
	aliases := make(map[string]int64, len(msg.Content.PollStart.Answers))
	for i, answer := range msg.Content.PollStart.Answers {
		aliases[answer.ID] = result.PollOptions[i].OptionID
	}
	response := pollMessageResponse(result, &metaid.MessageMetadata{
		PollID:        result.PollID,
		PollQuestion:  result.PollQuestion,
		PollAnswers:   result.PollOptions,
		PollOptions:   aliases,
		PollFetched:   true,
		PollUpdatedMS: result.TimestampMs,
	})
	response.PostSave = func(ctx context.Context, saved *database.Message) {
		if err := m.Main.DB.PutPollMessage(ctx, saved.Room, result.PollID, saved.RowID); err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to save poll lookup")
		}
	}
	return response, nil
}

func (m *MetaClient) HandleMatrixPollVote(ctx context.Context, msg *bridgev2.MatrixPollVote) (*bridgev2.MatrixMessageResponse, error) {
	if err := m.checkPollConnection(); err != nil {
		return nil, err
	}
	m.pollSendLock.Lock()
	defer m.pollSendLock.Unlock()
	meta := msg.VoteTo.Metadata.(*metaid.MessageMetadata)
	if meta.PollID != 0 && !meta.PollFetched {
		m.requestPoll(ctx, msg.Portal.PortalKey, meta.PollID, msg.VoteTo.ID, 0)
	}
	task, err := m.Main.MsgConv.PollVoteToMeta(msg)
	if err != nil {
		return nil, err
	}
	actorID := metaid.ParseUserLoginID(m.UserLogin.ID)
	previousVote := meta.PollVotes[actorID]
	previous := previousVote.OptionIDs
	if slices.Equal(previous, task.SelectedOptions) {
		return &bridgev2.MatrixMessageResponse{}, nil
	}
	result, err := m.sendPollTask(ctx, &pendingPollSend{
		portal:     msg.Portal.PortalKey,
		threadID:   task.ThreadKey,
		pollID:     task.PollID,
		previous:   previous,
		previousTS: previousVote.TimestampMS,
		selections: task.SelectedOptions,
	}, task)
	if err != nil {
		return nil, err
	}
	response := pollMessageResponse(result, &metaid.MessageMetadata{PollResponse: true})
	response.PostSave = func(ctx context.Context, _ *database.Message) {
		updated := *meta
		updated.PollVotes = maps.Clone(meta.PollVotes)
		if updated.PollVotes == nil {
			updated.PollVotes = make(map[int64]metaid.PollVote)
		}
		updated.PollVotes[actorID] = metaid.PollVote{OptionIDs: task.SelectedOptions, TimestampMS: result.TimestampMs}
		msg.VoteTo.Metadata = &updated
		if err := m.Main.Bridge.DB.Message.Update(ctx, msg.VoteTo); err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to save poll selection")
		}
	}
	return response, nil
}
