package messagix

import (
	"context"
	"sync"
	"time"

	"github.com/rs/zerolog"

	"go.mau.fi/mautrix-meta/pkg/messagix/datascript"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
)

var xmaDiagPending sync.Map

func unusableXMAMessageIDs(tbl *table.LSTable) []string {
	var ids []string
	rows := tbl.LSInsertXmaAttachment
	defer func() { tbl.LSInsertXmaAttachment = rows }()
	for _, xma := range rows {
		tbl.LSInsertXmaAttachment = []*table.LSInsertXmaAttachment{xma}
		if hasUnusableXMA(tbl) {
			ids = append(ids, xma.MessageId)
		}
	}
	return ids
}

func (c *Client) logUnusableXMAShapes(ctx context.Context, push *nativeMailboxPush, tbl *table.LSTable) {
	for _, id := range unusableXMAMessageIDs(tbl) {
		xmaDiagPending.Store(id, time.Now())
		var ctaShapes [][]map[string]any
		for _, cta := range tbl.LSInsertAttachmentCta {
			if cta.MessageId == id {
				ctaShapes = append(ctaShapes, datascript.DescribeRow(cta))
			}
		}
		zerolog.Ctx(ctx).Info().
			Str("xma_diag_message_id", id).
			Any("native_xma_args", push.XMACallShapes(id)).
			Any("native_cta_rows", ctaShapes).
			Ints64("procedures", push.Procedures).
			Msg("XMA diag: native XMA row has no renderable content")
	}
}

func (c *Client) logPendingXMAShapes(ctx context.Context, tbl *table.LSTable) {
	for _, xma := range tbl.LSInsertXmaAttachment {
		if _, ok := xmaDiagPending.LoadAndDelete(xma.MessageId); !ok {
			continue
		}
		var ctaShapes [][]map[string]any
		for _, cta := range tbl.LSInsertAttachmentCta {
			if cta.MessageId == xma.MessageId {
				ctaShapes = append(ctaShapes, datascript.DescribeRow(cta))
			}
		}
		zerolog.Ctx(ctx).Info().
			Str("xma_diag_message_id", xma.MessageId).
			Any("web_xma_row", datascript.DescribeRow(xma)).
			Any("web_cta_rows", ctaShapes).
			Msg("XMA diag: web XMA row for native gap")
	}
	xmaDiagPending.Range(func(k, v any) bool {
		if time.Since(v.(time.Time)) > time.Hour {
			xmaDiagPending.Delete(k)
		}
		return true
	})
}

func (c *Client) logMetadataDataclassShapes(ctx context.Context, push *nativeMailboxPush) {
	if len(push.MetadataDataclassCalls) == 0 {
		return
	}
	pending := false
	xmaDiagPending.Range(func(k, v any) bool {
		pending = true
		return false
	})
	for _, args := range push.MetadataDataclassCalls {
		var matched string
		shapes := make([]map[string]any, 0, len(args))
		for i, arg := range args {
			if s, ok := arg.(string); ok {
				if _, isPending := xmaDiagPending.Load(s); isPending {
					matched = s
				}
			}
			if arg == nil {
				continue
			}
			desc := datascript.DescribeValue(arg)
			desc["literal"] = i
			shapes = append(shapes, desc)
		}
		if matched == "" && !pending {
			continue
		}
		zerolog.Ctx(ctx).Info().
			Str("xma_diag_message_id", matched).
			Any("metadata_dataclass_args", shapes).
			Ints64("procedures", push.Procedures).
			Msg("XMA diag: native setMessageMetadataDataclass call")
	}
}
