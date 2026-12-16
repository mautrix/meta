package msgconv

import (
	"context"
	"encoding/json"

	"github.com/rs/zerolog"
	"github.com/tidwall/gjson"

	"go.mau.fi/mautrix-meta/pkg/messagix"
	"go.mau.fi/mautrix-meta/pkg/messagix/bloks"
	"go.mau.fi/mautrix-meta/pkg/messagix/datascript"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
)

func describeTemplate(payload gjson.Result) map[string]any {
	out := map[string]any{"exists": payload.Exists(), "json_type": payload.Type.String()}
	if payload.Type != gjson.String {
		out["raw_len"] = len(payload.Raw)
		return out
	}
	str := payload.String()
	out["len"] = len(str)
	var bundle bloks.BloksBundle
	if err := json.Unmarshal([]byte(str), &bundle); err != nil {
		out["parse_error"] = true
		return out
	}
	var texts, emptyTexts, buttons int
	for _, text := range bundle.FindDescendants(func(comp *bloks.BloksTreeComponent) bool {
		return comp.ComponentID == "bk.components.Text"
	}) {
		if text.GetAttribute("text") == "" {
			emptyTexts++
			continue
		}
		texts++
		if text.FindAncestor(func(comp *bloks.BloksTreeComponent) bool {
			return findBloksOnClick(comp, "bk.action.xs.SendTextMessageCTA") != nil
		}) != nil {
			buttons++
		}
	}
	components := map[string]int{}
	for _, comp := range bundle.FindDescendants(func(comp *bloks.BloksTreeComponent) bool { return true }) {
		if len(components) < 40 {
			components[string(comp.ComponentID)]++
		}
	}
	image := bundle.FindDescendant(func(comp *bloks.BloksTreeComponent) bool {
		return comp.ComponentID == "bk.components.Image"
	}).GetAttribute("url")
	out["texts"] = texts
	out["empty_texts"] = emptyTexts
	out["buttons"] = buttons
	out["has_image_url"] = image != ""
	out["components"] = components
	return out
}

func logXMADiag(ctx context.Context, att *table.WrappedXMA) {
	dc := gjson.Parse(att.XmaDataclass)
	var items []map[string]any
	dc.Get("content.list").ForEach(func(_, item gjson.Result) bool {
		items = append(items, map[string]any{
			"typename": item.Get("__typename").String(),
			"keys":     datascript.DescribeValue(item.Raw)["json"],
			"template": describeTemplate(item.Get("custom_template_data.payload")),
		})
		return len(items) < 20
	})
	var cta []map[string]any
	if att.CTA != nil {
		cta = datascript.DescribeRow(att.CTA)
	}
	zerolog.Ctx(ctx).Info().
		Str("xma_diag_message_id", att.MessageId).
		Any("xma_row", datascript.DescribeRow(att.LSInsertXmaAttachment)).
		Any("cta_row", cta).
		Any("dataclass_keys", datascript.DescribeValue(att.XmaDataclass)["json"]).
		Str("content_typename", dc.Get("content.__typename").String()).
		Any("single_template", describeTemplate(dc.Get("content.custom_template_data.payload"))).
		Any("list_items", items).
		Msg("XMA diag: converter could not render XMA")
	messagix.NoteXMADiag(att.MessageId)
}
