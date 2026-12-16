package messagix

import (
	"context"
	"sync"
	"time"

	"github.com/rs/zerolog"

	"go.mau.fi/mautrix-meta/pkg/messagix/datascript"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/messagix/xmatemplate"
)

var xmaDiagPending sync.Map

func NoteXMADiag(messageID string) {
	xmaDiagPending.Store(messageID, time.Now())
}

func (c *Client) logHeldXMAShapes(ctx context.Context, push *nativeMailboxPush, tbl *table.LSTable) {
	if push.complete || !push.Program.Complete() {
		return
	}
	upsert, insert := tbl.WrapMessages()
	messages := insert
	for _, chat := range upsert {
		messages = append(messages, chat.Messages...)
	}
	for _, msg := range messages {
		if msg.IsUnsent || msg.PollID != 0 {
			continue
		}
		for _, xma := range msg.XMAAttachments {
			if xma.IsURLPreview() || xma.IsPoll() || xmatemplate.Renderable(xma) {
				continue
			}
			NoteXMADiag(xma.MessageId)
			zerolog.Ctx(ctx).Info().
				Str("xma_diag_message_id", xma.MessageId).
				Any("xma_row", datascript.DescribeRow(xma.LSInsertXmaAttachment)).
				Int("items", len(xma.Items)).
				Any("item_rows", datascript.DescribeItems(xma.Items)).
				Any("dataclass", xmatemplate.DescribeDataclass(xma.XmaDataclass)).
				Ints64("sequence_ids", push.SequenceIDs).
				Msg("XMA diag: held native push with unrenderable XMA")
		}
	}
}

func (c *Client) logPendingXMAShapes(ctx context.Context, tbl *table.LSTable) {
	for _, xma := range tbl.LSInsertXmaAttachment {
		if _, ok := xmaDiagPending.LoadAndDelete(xma.MessageId); !ok {
			continue
		}
		zerolog.Ctx(ctx).Info().
			Str("xma_diag_message_id", xma.MessageId).
			Any("next_xma_row", datascript.DescribeRow(xma)).
			Any("next_dataclass", xmatemplate.DescribeDataclass(xma.XmaDataclass)).
			Strs("table_fields", tbl.NonNilFields()).
			Msg("XMA diag: next table with the same XMA message")
	}
	xmaDiagPending.Range(func(k, v any) bool {
		if time.Since(v.(time.Time)) > time.Hour {
			xmaDiagPending.Delete(k)
		}
		return true
	})
}
