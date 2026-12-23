package messagix

import (
	"context"
	"errors"
	"slices"

	"github.com/rs/zerolog"

	"go.mau.fi/mautrix-meta/pkg/messagix/datascript"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
)

type nativeMailboxPush struct {
	*datascript.Program
	covered        bool
	syncFailed     bool
	hasThreadRange bool
}

// dropped reports whether the push changed something the bridge didn't apply.
func (push *nativeMailboxPush) dropped() bool {
	return !push.Complete() && push.HasChanges()
}

// hasAdminMessage reports admin messages whose side effects the native push may not carry, like a
// group photo change. Poll admin messages are fine: the push has the poll rows that describe them.
func hasAdminMessage(tbl *table.LSTable) bool {
	pollMessages := make(map[string]struct{})
	for _, poll := range tbl.LSAddPollForThread {
		pollMessages[poll.LastUpdateMessageID] = struct{}{}
	}
	for _, summary := range tbl.LSUpdatePollAdminMessageSummary {
		pollMessages[summary.MessageID] = struct{}{}
	}
	for _, poll := range tbl.LSVerifyPollExists {
		pollMessages[poll.MessageID] = struct{}{}
	}
	for _, option := range tbl.LSAddPollOptionV2 {
		pollMessages[option.MessageID] = struct{}{}
	}
	for _, vote := range tbl.LSAddPollVoteV2 {
		pollMessages[vote.MessageID] = struct{}{}
	}
	for _, vote := range tbl.LSRemovePollVoteV2 {
		pollMessages[vote.MessageID] = struct{}{}
	}
	isUnexplained := func(id string, admin bool) bool {
		_, isPoll := pollMessages[id]
		return admin && !isPoll
	}
	for _, msg := range tbl.LSInsertMessage {
		if isUnexplained(msg.MessageId, msg.IsAdminMessage) {
			return true
		}
	}
	for _, msg := range tbl.LSUpsertMessage {
		if isUnexplained(msg.MessageId, msg.IsAdminMessage) {
			return true
		}
	}
	for _, msg := range tbl.LSDeleteThenInsertMessage {
		if isUnexplained(msg.MessageId, msg.IsAdminMessage) {
			return true
		}
	}
	return false
}

func (c *Client) handleNativeMailboxFrame(ctx context.Context, syncGroup int64, frame []byte) (*nativeMailboxPush, error) {
	payload, ok := parseNativeMailboxPayload(frame)
	if !ok {
		return nil, errors.New("invalid native mailbox response")
	}
	return c.handleNativeMailboxPayload(ctx, syncGroup, payload)
}

func (c *Client) handleNativeMailboxPayload(ctx context.Context, syncGroup int64, payload []byte) (*nativeMailboxPush, error) {
	if len(payload) == 0 {
		return &nativeMailboxPush{Program: &datascript.Program{}, covered: true}, nil
	}
	program, err := datascript.Parse(payload)
	if err != nil {
		return nil, err
	}
	push := &nativeMailboxPush{Program: program}
	tbl, rows := push.Table()
	for _, hint := range tbl.LSSetRegionHint {
		if hint.Unknown0 == nativeMailboxSyncGroup {
			c.nativeMailbox.setRegionHint(hint.RegionHint)
		}
	}
	complete := push.Complete()
	push.syncFailed = len(tbl.LSHandleSyncFailure) > 0
	native := c.UseNativeTransport()
	deliver := complete || (native && !push.syncFailed)
	push.hasThreadRange = deliver && len(tbl.LSUpsertSyncGroupThreadsRange) > 0
	push.covered = complete && !hasAdminMessage(tbl)
	if syncGroup == nativeMailboxSyncGroup {
		c.nativeMailbox.notePush(push)
	}
	logEvt := zerolog.Ctx(ctx).Debug()
	if (!complete && push.HasChanges()) || (native && (len(push.Unknown) > 0 || len(push.Unresolved) > 0)) {
		logEvt = zerolog.Ctx(ctx).Warn()
	}
	if push.syncFailed {
		logEvt = logEvt.Str("sync_error", tbl.LSHandleSyncFailure[0].ErrorMessage)
	}
	logEvt.
		Int64("database_id", syncGroup).
		Int("payload_bytes", len(payload)).
		Ints64("procedures", push.Procedures).
		Ints64("sequence_ids", push.SequenceIDs).
		Int("rows", rows).
		Ints64("unresolved", push.Unresolved).
		Ints64("unknown", push.Unknown).
		Bool("covered", push.covered).
		Msg("Received native mailbox push")
	if deliver && native && c.syncManager != nil {
		if len(tbl.LSUpsertSyncGroupThreadsRange) > 0 {
			if err := c.syncManager.updateThreadRanges(tbl.LSUpsertSyncGroupThreadsRange); err != nil {
				zerolog.Ctx(ctx).Warn().Err(err).Int64("database_id", syncGroup).Msg("Failed to update thread ranges from native mailbox push")
			}
			tbl.LSUpsertSyncGroupThreadsRange = nil
		} else if slices.Contains(push.Procedures, datascript.ClearSyncGroupThreadRangeLoadingState) {
			c.syncManager.markThreadRangeUpdated(syncGroup)
		}
	}
	if deliver && rows > 0 {
		c.HandleEvent(ctx, tbl)
	}
	return push, nil
}
