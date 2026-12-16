package xmatemplate

import (
	"encoding/json"
	"fmt"

	"go.mau.fi/mautrix-meta/pkg/messagix/bloks"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
)

type Template struct {
	Lines       []string
	Buttons     []string
	ExternalURL string
	ImageURL    string
}

func (t *Template) HasText() bool {
	return t != nil && (len(t.Lines) > 0 || len(t.Buttons) > 0)
}

type xmaCustomTemplateData struct {
	Payload string `json:"payload"`
}

// xmaTemplateDataclass is the content of an XMA dataclass: XMSGXmaSingleContent has one
// custom_template_data, XMSGXmaMultiContent has a list of items that each have one.
type xmaTemplateDataclass struct {
	Content struct {
		CustomTemplateData *xmaCustomTemplateData `json:"custom_template_data"`
		List               []struct {
			CustomTemplateData *xmaCustomTemplateData `json:"custom_template_data"`
		} `json:"list"`
	} `json:"content"`
}

// Payloads returns the Bloks template payloads of an XMA dataclass in display order.
func Payloads(dataclass string) []string {
	var dc xmaTemplateDataclass
	if dataclass == "" || json.Unmarshal([]byte(dataclass), &dc) != nil {
		return nil
	}
	var payloads []string
	if dc.Content.CustomTemplateData != nil {
		payloads = append(payloads, dc.Content.CustomTemplateData.Payload)
	}
	for _, item := range dc.Content.List {
		if item.CustomTemplateData != nil {
			payloads = append(payloads, item.CustomTemplateData.Payload)
		}
	}
	return payloads
}

// Parse extracts what the bridge renders from a Bloks template payload.
func findBloksCall(node *bloks.BloksScriptNode, scripts map[bloks.BloksScriptID]bloks.BloksTreeScript, fn bloks.BloksFunctionID, visited map[bloks.BloksScriptID]struct{}) *bloks.BloksScriptFuncall {
	if node == nil {
		return nil
	}
	call, ok := node.Content.(*bloks.BloksScriptFuncall)
	if !ok {
		return nil
	} else if call.Function == fn {
		return call
	}
	if call.Function == "bk.action.bloks.GetScript" && len(call.Args) > 0 {
		if lit, ok := call.Args[0].Content.(*bloks.BloksScriptLiteral); ok {
			id, _ := lit.Value().(string)
			script, ok := scripts[bloks.BloksScriptID(id)]
			if _, seen := visited[bloks.BloksScriptID(id)]; ok && !seen {
				visited[bloks.BloksScriptID(id)] = struct{}{}
				if found := findBloksCall(&script.AST, scripts, fn, visited); found != nil {
					return found
				}
			}
		}
	}
	for idx := range call.Args {
		if found := findBloksCall(&call.Args[idx], scripts, fn, visited); found != nil {
			return found
		}
	}
	return nil
}

func findBloksOnClick(comp *bloks.BloksTreeComponent, scripts map[bloks.BloksScriptID]bloks.BloksTreeScript, fn bloks.BloksFunctionID) *bloks.BloksScriptFuncall {
	handlers := []*bloks.BloksTreeScript{comp.GetScript("on_click")}
	for _, ext := range comp.GetChildren("extensions") {
		handlers = append(handlers, ext.GetScript("on_touch_up"))
	}
	for _, handler := range handlers {
		if handler == nil {
			continue
		} else if call := findBloksCall(&handler.AST, scripts, fn, map[bloks.BloksScriptID]struct{}{}); call != nil {
			return call
		}
	}
	return nil
}

func Parse(payload string) (*Template, error) {
	var bundle bloks.BloksBundle
	if err := json.Unmarshal([]byte(payload), &bundle); err != nil {
		return nil, err
	}
	template := &Template{}
	for _, text := range bundle.FindDescendants(func(comp *bloks.BloksTreeComponent) bool {
		return comp.ComponentID == "bk.components.Text"
	}) {
		str := text.GetAttribute("text")
		if str == "" {
			continue
		}
		if text.FindAncestor(func(comp *bloks.BloksTreeComponent) bool {
			return findBloksOnClick(comp, bundle.Layout.Payload.Scripts, "bk.action.xs.SendTextMessageCTA") != nil
		}) != nil {
			template.Buttons = append(template.Buttons, fmt.Sprintf("<%s>", str))
		} else {
			template.Lines = append(template.Lines, str)
		}
	}
	bundle.FindDescendant(func(comp *bloks.BloksTreeComponent) bool {
		if call := findBloksOnClick(comp, bundle.Layout.Payload.Scripts, "bk.action.navigation.OpenUrlV2"); call != nil && len(call.Args) > 0 {
			if lit, ok := call.Args[0].Content.(*bloks.BloksScriptLiteral); ok {
				template.ExternalURL, _ = lit.Value().(string)
			}
		}
		return template.ExternalURL != ""
	})
	template.ImageURL = bundle.FindDescendant(func(comp *bloks.BloksTreeComponent) bool {
		return comp.ComponentID == "bk.components.Image"
	}).GetAttribute("url")
	return template, nil
}

// Renderable reports whether the message converter can show something for the attachment
// other than an "Unrecognized XMA attachment type" notice.
func Renderable(xma *table.WrappedXMA) bool {
	if xma.IsLiveLocation() || xma.IsCallLog() || xma.PlayableUrl != "" || xma.PreviewUrl != "" ||
		xma.TitleText != "" || len(xma.Items) > 0 {
		return true
	}
	for _, payload := range Payloads(xma.XmaDataclass) {
		if template, _ := Parse(payload); template.HasText() {
			return true
		}
	}
	return false
}

// HasUnrenderable reports whether any message in the table has an XMA attachment that the
// message converter would only show as a notice.
func HasUnrenderable(tbl *table.LSTable) bool {
	if len(tbl.LSInsertXmaAttachment) == 0 {
		return false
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
			if !xma.IsURLPreview() && !xma.IsPoll() && !Renderable(xma) {
				return true
			}
		}
	}
	return false
}
