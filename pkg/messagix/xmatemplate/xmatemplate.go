package xmatemplate

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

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

type customTemplateData struct {
	Payload string `json:"payload"`
}

type templateDataclass struct {
	Content struct {
		CustomTemplateData *customTemplateData `json:"custom_template_data"`
		List               []struct {
			CustomTemplateData *customTemplateData `json:"custom_template_data"`
		} `json:"list"`
	} `json:"content"`
}

func Payloads(dataclass string) []string {
	var dc templateDataclass
	if err := json.Unmarshal([]byte(dataclass), &dc); err != nil {
		return nil
	}
	templates := []*customTemplateData{dc.Content.CustomTemplateData}
	for _, item := range dc.Content.List {
		templates = append(templates, item.CustomTemplateData)
	}
	payloads := make([]string, len(templates))
	for i, template := range templates {
		if template != nil {
			payloads[i] = template.Payload
		}
	}
	return payloads
}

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

func imageURL(bundle *bloks.BloksBundle) string {
	return bundle.FindDescendant(func(comp *bloks.BloksTreeComponent) bool {
		return comp.ComponentID == "bk.components.Image"
	}).GetAttribute("url")
}

func XMAPayloads(xma *table.WrappedXMA) []string {
	if xma.XmaDataclass == "" && xma.BloksPayload != "" {
		return []string{xma.BloksPayload}
	}
	return Payloads(xma.XmaDataclass)
}

func ImageURLs(xma *table.WrappedXMA) map[int]string {
	urls := make(map[int]string)
	for i, payload := range XMAPayloads(xma) {
		if payload == "" {
			continue
		}
		var bundle bloks.BloksBundle
		if json.Unmarshal([]byte(payload), &bundle) != nil {
			continue
		}
		if url := imageURL(&bundle); url != "" {
			urls[i] = url
		}
	}
	return urls
}

func Parse(ctx context.Context, payload string) (*Template, error) {
	var bundle bloks.BloksBundle
	if err := json.Unmarshal([]byte(payload), &bundle); err != nil {
		return nil, err
	}
	template := &Template{}
	scripts := bundle.Layout.Payload.Scripts
	texts := bundle.FindDescendants(func(comp *bloks.BloksTreeComponent) bool {
		return comp.ComponentID == "bk.components.Text"
	})
	boundTexts := bloksOnBindTexts(ctx, &bundle, texts)
	for _, text := range texts {
		str := text.GetAttribute("text")
		if str == "" {
			str = boundTexts[text]
		}
		if str == "" {
			continue
		}
		isButton := text.FindAncestor(func(comp *bloks.BloksTreeComponent) bool {
			return findBloksOnClick(comp, scripts, "bk.action.xs.SendTextMessageCTA") != nil
		}) != nil
		if isButton {
			template.Buttons = append(template.Buttons, fmt.Sprintf("<%s>", str))
		} else {
			template.Lines = append(template.Lines, str)
		}
	}
	bundle.FindDescendant(func(comp *bloks.BloksTreeComponent) bool {
		if call := findBloksOnClick(comp, scripts, "bk.action.navigation.OpenUrlV2"); call != nil && len(call.Args) > 0 {
			if lit, ok := call.Args[0].Content.(*bloks.BloksScriptLiteral); ok {
				template.ExternalURL, _ = lit.Value().(string)
			}
		}
		return template.ExternalURL != ""
	})
	template.ImageURL = imageURL(&bundle)
	return template, nil
}

func bloksOnBindTexts(ctx context.Context, bundle *bloks.BloksBundle, texts []*bloks.BloksTreeComponent) map[*bloks.BloksTreeComponent]string {
	var pending []*bloks.BloksTreeComponent
	for _, text := range texts {
		if text.GetAttribute("text") == "" && text.Attributes["on_bind"] != nil {
			pending = append(pending, text)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	result := make(chan map[*bloks.BloksTreeComponent]string, 1)
	go func() {
		out := make(map[*bloks.BloksTreeComponent]string)
		defer func() {
			recover()
			result <- out
		}()
		interp, err := bloks.NewInterpreter(ctx, bundle, &bloks.InterpBridge{}, nil, true)
		if err != nil {
			return
		}
		for _, text := range pending {
			if str := evalBloksOnBind(ctx, interp, text); str != "" {
				out[text] = str
			}
		}
	}()
	select {
	case out := <-result:
		return out
	case <-ctx.Done():
		return nil
	}
}

func evalBloksOnBind(ctx context.Context, interp *bloks.Interpreter, text *bloks.BloksTreeComponent) string {
	var scripts []*bloks.BloksTreeScript
	switch content := text.Attributes["on_bind"].BloksTreeNodeContent.(type) {
	case *bloks.BloksTreeScript:
		scripts = append(scripts, content)
	case *bloks.BloksTreeScriptSet:
		for _, script := range content.Scripts {
			script := script
			scripts = append(scripts, &script)
		}
	}
	bindCtx := bloks.InterpBindThis(ctx, text)
	for _, script := range scripts {
		lit, err := interp.Evaluate(bindCtx, &script.AST)
		if err != nil || lit == nil {
			continue
		}
		if str, ok := lit.Value().(string); ok && str != "" {
			return str
		}
	}
	return ""
}

func RemoveLPHP(addr string) string {
	parsed, _ := url.Parse(addr)
	if parsed != nil && parsed.Path == "/l.php" {
		return parsed.Query().Get("u")
	}
	return addr
}

type ItemCard struct {
	Lines       []string
	Buttons     []string
	ExternalURL string

	MediaURL    string
	MediaMime   string
	Width       int
	Height      int
	ExpiresAtMs int64
	IsFile      bool
}

func Item(item *table.LSInsertAttachmentItem, ctaURL string) *ItemCard {
	card := &ItemCard{}
	for _, text := range []string{item.TitleText, item.SubtitleText} {
		if text != "" {
			card.Lines = append(card.Lines, text)
		}
	}
	for _, title := range []string{item.Cta1Title, item.Cta2Title, item.Cta3Title} {
		if title != "" {
			card.Buttons = append(card.Buttons, fmt.Sprintf("<%s>", title))
		}
	}
	switch {
	case item.PreviewUrl != "":
		card.MediaURL, card.MediaMime = item.PreviewUrl, item.PreviewUrlMimeType
		card.Width, card.Height = int(item.PreviewWidth), int(item.PreviewHeight)
		card.ExpiresAtMs = item.PreviewUrlExpirationTimestampMs
	case item.ImageUrl != "":
		card.MediaURL = item.ImageUrl
	case item.PlayableUrl != "":
		card.MediaURL, card.MediaMime, card.IsFile = item.PlayableUrl, item.PlayableUrlMimeType, true
		card.ExpiresAtMs = item.PlayableUrlExpirationTimestampMs
	}
	if len(card.Lines) == 0 && len(card.Buttons) == 0 && card.MediaURL == "" && item.DefaultCtaTitle != "" {
		card.Lines = append(card.Lines, item.DefaultCtaTitle)
	}
	if len(card.Lines) == 0 && len(card.Buttons) == 0 && card.MediaURL == "" {
		return nil
	}
	card.ExternalURL = RemoveLPHP(cmp.Or(item.DefaultActionUrl, ctaURL))
	if !strings.HasPrefix(card.ExternalURL, "https://") && !strings.HasPrefix(card.ExternalURL, "http://") {
		card.ExternalURL = ""
	}
	return card
}

func Renderable(ctx context.Context, xma *table.WrappedXMA) bool {
	if xma.IsLiveLocation() || xma.IsCallLog() || xma.PlayableUrl != "" || xma.PreviewUrl != "" || xma.TitleText != "" {
		return true
	}
	for _, payload := range XMAPayloads(xma) {
		if payload == "" {
			continue
		}
		if template, _ := Parse(ctx, payload); template.HasText() {
			return true
		}
	}
	for _, item := range xma.Items {
		if Item(item, "") != nil {
			return true
		}
	}
	return false
}

func UnrenderableThreads(ctx context.Context, tbl *table.LSTable) map[int64]struct{} {
	if len(tbl.LSInsertXmaAttachment) == 0 {
		return nil
	}
	var threads map[int64]struct{}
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
			if !xma.IsURLPreview() && !xma.IsPoll() && !Renderable(ctx, xma) {
				if threads == nil {
					threads = make(map[int64]struct{})
				}
				threads[msg.ThreadKey] = struct{}{}
			}
		}
	}
	return threads
}
