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

func NoteXMADiag(messageID string) {
	xmaDiagPending.Store(messageID, time.Now())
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
			Any("next_xma_row", datascript.DescribeRow(xma)).
			Any("next_cta_rows", ctaShapes).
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
