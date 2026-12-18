package messagix

import (
	"context"
	"errors"

	"github.com/rs/zerolog"

	"go.mau.fi/mautrix-meta/pkg/messagix/datascript"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/messagix/xmatemplate"
)

type nativeMailboxPush struct {
	*datascript.Program
	complete bool
	withheld bool
	covered  bool
}

// dropped reports whether the push changed something the bridge didn't apply.
func (push *nativeMailboxPush) dropped() bool {
	return (!push.complete || push.withheld) && push.HasChanges()
}

func nativeMailboxNextCursor(payload []byte) (string, error) {
	program, err := datascript.Parse(payload)
	if err != nil {
		return "", err
	} else if program.NextCursor == "" {
		return "", errors.New("no next cursor in native mailbox payload")
	}
	return program.NextCursor, nil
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

func (c *Client) handleNativeMailboxFrame(ctx context.Context, frame []byte) (*nativeMailboxPush, error) {
	resp, ok := parseNativeMailboxResponse(frame)
	if !ok {
		return nil, errors.New("invalid native mailbox response")
	}
	return c.handleNativeMailboxPayload(ctx, resp.PayloadBytes())
}

func (c *Client) handleNativeMailboxPayload(ctx context.Context, payload []byte) (*nativeMailboxPush, error) {
	if len(payload) == 0 {
		return &nativeMailboxPush{Program: &datascript.Program{}, complete: true, covered: true}, nil
	}
	program, err := datascript.Parse(payload)
	if err != nil {
		return nil, err
	}
	push := &nativeMailboxPush{Program: program}
	tbl, rows := push.Table()
	push.complete = push.Complete()
	if held := xmatemplate.UnrenderableThreads(ctx, tbl); push.complete && len(held) > 0 {
		filterTableThreads(tbl, held, false)
		push.withheld = true
		c.nativeMailbox.holdCursor()
	}
	push.covered = push.complete && !push.withheld && !hasAdminMessage(tbl)
	c.nativeMailbox.notePush(push)
	zerolog.Ctx(ctx).Debug().
		Int("payload_bytes", len(payload)).
		Ints64("procedures", push.Procedures).
		Ints64("sequence_ids", push.SequenceIDs).
		Int("rows", rows).
		Ints64("unresolved", push.Unresolved).
		Ints64("unknown", push.Unknown).
		Bool("covered", push.covered).
		Msg("Received native mailbox push")
	if push.complete && rows > 0 {
		c.HandleEvent(ctx, tbl)
	}
	return push, nil
}
