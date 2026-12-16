package msgconv

import (
	"context"

	"github.com/rs/zerolog"

	"go.mau.fi/mautrix-meta/pkg/messagix"
	"go.mau.fi/mautrix-meta/pkg/messagix/datascript"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/messagix/xmatemplate"
)

func logXMADiag(ctx context.Context, att *table.WrappedXMA) {
	var cta []map[string]any
	if att.CTA != nil {
		cta = datascript.DescribeRow(att.CTA)
	}
	zerolog.Ctx(ctx).Info().
		Str("xma_diag_message_id", att.MessageId).
		Any("xma_row", datascript.DescribeRow(att.LSInsertXmaAttachment)).
		Any("cta_row", cta).
		Int("items", len(att.Items)).
		Any("item_rows", datascript.DescribeItems(att.Items)).
		Any("dataclass", xmatemplate.DescribeDataclass(att.XmaDataclass)).
		Msg("XMA diag: converter could not render XMA")
	messagix.NoteXMADiag(att.MessageId)
}
