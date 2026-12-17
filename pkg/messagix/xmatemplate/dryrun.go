package xmatemplate

import (
	"context"
	"fmt"
	"strings"
	"time"

	"go.mau.fi/mautrix-meta/pkg/messagix/bloks"
)

func errKind(err error) string {
	msg := err.Error()
	if i := strings.IndexAny(msg, " :"); i > 0 && i < 40 {
		msg = msg[:i]
	}
	return fmt.Sprintf("%T:%s", err, msg)
}

func describeLiteral(lit *bloks.BloksScriptLiteral) map[string]any {
	if lit == nil {
		return map[string]any{"kind": "nil"}
	}
	switch val := lit.Value().(type) {
	case string:
		return map[string]any{"kind": "string", "len": len(val)}
	case nil:
		return map[string]any{"kind": "null"}
	default:
		return map[string]any{"kind": fmt.Sprintf("%T", val)}
	}
}

func dryRunScript(ctx context.Context, interp *bloks.Interpreter, payload *bloks.BloksPayload, text *bloks.BloksTreeComponent, script *bloks.BloksTreeScript) (out map[string]any) {
	out = map[string]any{}
	defer func() {
		if r := recover(); r != nil {
			out["panic"] = fmt.Sprintf("%T", r)
		}
	}()
	ctx = bloks.InterpBindThis(ctx, text)
	if call, ok := script.AST.Content.(*bloks.BloksScriptFuncall); ok {
		out["top_func"] = string(call.Function)
		if call.Function == "bk.action.template.Make" && len(call.Args) > 0 {
			if lit, ok := call.Args[0].Content.(*bloks.BloksScriptLiteral); ok {
				id, _ := lit.Value().(string)
				target, found := payload.Scripts[bloks.BloksScriptID(id)]
				out["template_script_found"] = found
				_, out["template_in_templates"] = payload.Templates[bloks.BloksTemplateID(id)]
				for _, e := range payload.Embedded {
					if string(e.ID) == id {
						out["template_in_embedded"] = true
					}
				}
				if found {
					var args []any
					for idx := range call.Args[1:] {
						arg, err := interp.Evaluate(ctx, &call.Args[1+idx])
						if err != nil {
							out["template_arg_error"] = errKind(err)
							return
						}
						args = append(args, arg)
					}
					res, err := interp.Evaluate(bloks.InterpBindArgs(ctx, args...), &target.AST)
					if err != nil {
						out["template_error"] = errKind(err)
					} else {
						out["template_result"] = describeLiteral(res)
					}
				}
			}
		}
	}
	res, err := interp.Evaluate(ctx, &script.AST)
	if err != nil {
		out["error"] = errKind(err)
	} else {
		out["result"] = describeLiteral(res)
	}
	if after := text.GetAttribute("text"); after != "" {
		out["text_attr_len_after"] = len(after)
	}
	return
}

func DryRunOnBind(bundle *bloks.BloksBundle) (results []map[string]any) {
	defer func() {
		if r := recover(); r != nil {
			results = append(results, map[string]any{"panic": fmt.Sprintf("%T", r)})
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	interp, err := bloks.NewInterpreter(ctx, bundle, &bloks.InterpBridge{}, nil, true)
	if err != nil {
		return []map[string]any{{"interp_error": errKind(err)}}
	}
	payload := &bundle.Layout.Payload
	for _, text := range bundle.FindDescendants(func(comp *bloks.BloksTreeComponent) bool {
		return comp.ComponentID == "bk.components.Text"
	}) {
		if len(results) == 10 {
			break
		}
		entry := map[string]any{"has_text": text.GetAttribute("text") != ""}
		attr := text.Attributes["on_bind"]
		switch content := attrContent(attr).(type) {
		case *bloks.BloksTreeScript:
			entry["run"] = dryRunScript(ctx, interp, payload, text, content)
		case *bloks.BloksTreeScriptSet:
			var runs []map[string]any
			for _, script := range content.Scripts {
				script := script
				runs = append(runs, dryRunScript(ctx, interp, payload, text, &script))
			}
			entry["runs"] = runs
		case nil:
			entry["on_bind"] = "none"
		case *bloks.BloksTreeLiteral:
			entry["on_bind"] = "literal"
			entry["literal"] = describeTreeLiteral(content, payload)
		default:
			entry["on_bind"] = fmt.Sprintf("%T", content)
		}
		results = append(results, entry)
	}
	return
}

func attrContent(node *bloks.BloksTreeNode) bloks.BloksTreeNodeContent {
	if node == nil {
		return nil
	}
	return node.BloksTreeNodeContent
}

func describeTreeLiteral(lit *bloks.BloksTreeLiteral, payload *bloks.BloksPayload) map[string]any {
	out := map[string]any{"type": fmt.Sprintf("%T", lit.BloksJavaScriptValue)}
	str, ok := lit.BloksJavaScriptValue.(string)
	if !ok {
		if arr, ok := lit.BloksJavaScriptValue.([]any); ok {
			out["array_len"] = len(arr)
			var kinds []string
			for _, el := range arr {
				if len(kinds) == 6 {
					break
				}
				if s, ok := el.(string); ok {
					kinds = append(kinds, fmt.Sprintf("string:%d:script=%t", len(s), strings.HasPrefix(s, "\t") || strings.HasPrefix(s, "(")))
				} else {
					kinds = append(kinds, fmt.Sprintf("%T", el))
				}
			}
			out["array_kinds"] = kinds
		}
		return out
	}
	out["len"] = len(str)
	out["has_space"] = strings.Contains(str, " ")
	_, out["is_script_id"] = payload.Scripts[bloks.BloksScriptID(str)]
	for _, v := range payload.Variables {
		if string(v.ID) == str {
			out["is_variable_id"] = true
		}
	}
	for _, v := range payload.Values {
		if string(v.ID) == str {
			out["is_value_id"] = true
		}
	}
	return out
}
