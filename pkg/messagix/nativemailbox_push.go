package messagix

import (
	"context"
	"errors"
	"strings"

	"github.com/rs/zerolog"
	"github.com/tidwall/gjson"

	"go.mau.fi/mautrix-meta/pkg/messagix/datascript"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
)

type nativeMailboxPush struct {
	*datascript.Program
	complete bool
	covered  bool
}

// dropped reports whether the push changed something the bridge didn't apply.
func (push *nativeMailboxPush) dropped() bool {
	return !push.complete && push.HasChanges()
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

func hasUnusableXMA(tbl *table.LSTable) bool {
	skip := make(map[string]bool)
	for _, msg := range tbl.LSInsertMessage {
		skip[msg.MessageId] = skip[msg.MessageId] || msg.IsUnsent
	}
	for _, msg := range tbl.LSUpsertMessage {
		skip[msg.MessageId] = skip[msg.MessageId] || msg.IsUnsent
	}
	for _, msg := range tbl.LSDeleteThenInsertMessage {
		skip[msg.MessageId] = skip[msg.MessageId] || msg.IsUnsent
	}
	for _, poll := range tbl.LSAddPollForThread {
		skip[poll.LastUpdateMessageID] = true
	}
	for _, update := range tbl.LSUpdatePollAdminMessageSummary {
		skip[update.MessageID] = true
	}
	for _, poll := range tbl.LSVerifyPollExists {
		skip[poll.MessageID] = true
	}
	ctas := make(map[string]*table.LSInsertAttachmentCta, len(tbl.LSInsertAttachmentCta))
	for _, cta := range tbl.LSInsertAttachmentCta {
		ctas[cta.AttachmentFbid] = cta
	}
	for _, xma := range tbl.LSInsertXmaAttachment {
		if skipped, ok := skip[xma.MessageId]; !ok || skipped {
			continue
		} else if cta := ctas[xma.AttachmentFbid]; cta != nil && (strings.HasPrefix(cta.Type_, "xma_poll_") ||
			strings.HasPrefix(cta.Type_, "xma_rtc_") ||
			cta.Type_ == "xma_live_location_sharing" ||
			(cta.Type_ == "xma_web_url" && cta.TargetId == 0 && cta.NativeUrl == "" && strings.Contains(cta.ActionUrl, "/l.php?"))) {
			continue
		}
		if xma.PlayableUrl == "" && xma.PreviewUrl == "" && xma.TitleText == "" &&
			gjson.Get(xma.XmaDataclass, "content.custom_template_data.payload").String() == "" {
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
	push.complete = push.Complete() && !hasUnusableXMA(tbl)
	c.logUnusableXMAShapes(ctx, push, tbl)
	c.logMetadataDataclassShapes(ctx, push)
	push.covered = push.complete && !hasAdminMessage(tbl)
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
