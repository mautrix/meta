package xmatemplate

import (
	"encoding/json"
	"sort"

	"github.com/tidwall/gjson"

	"go.mau.fi/mautrix-meta/pkg/messagix/bloks"
)

type walkStats struct {
	components map[string]int
	attrKeys   map[string]int
	stringAttr map[string]int
	nodes      int
}

func (ws *walkStats) node(n *bloks.BloksTreeNode) {
	if n == nil || ws.nodes > 5000 {
		return
	}
	switch content := n.BloksTreeNodeContent.(type) {
	case *bloks.BloksTreeComponent:
		ws.component(content)
	case *bloks.BloksTreeComponentList:
		for _, comp := range *content {
			ws.component(comp)
		}
	}
}

func (ws *walkStats) component(comp *bloks.BloksTreeComponent) {
	if comp == nil {
		return
	}
	ws.nodes++
	ws.components[string(comp.ComponentID)]++
	for key, attr := range comp.Attributes {
		ws.attrKeys[string(comp.ComponentID)+"."+string(key)]++
		if comp.GetAttribute(key) != "" {
			ws.stringAttr[string(comp.ComponentID)+"."+string(key)]++
		}
		ws.node(attr)
	}
}

func top(m map[string]int, n int) map[string]int {
	if len(m) <= n {
		return m
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return m[keys[i]] > m[keys[j]] })
	out := make(map[string]int, n)
	for _, k := range keys[:n] {
		out[k] = m[k]
	}
	return out
}

// Describe returns the structure of a Bloks template payload without any of its content.
func Describe(payload gjson.Result) map[string]any {
	out := map[string]any{"exists": payload.Exists(), "json_type": payload.Type.String()}
	if payload.Type != gjson.String {
		out["raw_len"] = len(payload.Raw)
		return out
	}
	str := payload.String()
	out["len"] = len(str)
	var raw map[string]any
	if json.Unmarshal([]byte(str), &raw) == nil {
		keys := make([]string, 0, len(raw))
		for k := range raw {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out["top_keys"] = keys
		if layout, ok := raw["layout"].(map[string]any); ok {
			if bp, ok := layout["bloks_payload"].(map[string]any); ok {
				bpKeys := map[string]int{}
				for k, v := range bp {
					switch typed := v.(type) {
					case []any:
						bpKeys[k] = len(typed)
					case map[string]any:
						bpKeys[k] = len(typed)
					default:
						bpKeys[k] = -1
					}
				}
				out["bloks_payload_sizes"] = bpKeys
			}
		}
	}
	var bundle bloks.BloksBundle
	if err := json.Unmarshal([]byte(str), &bundle); err != nil {
		out["parse_error"] = true
		return out
	}
	if template, err := Parse(str); err == nil {
		out["lines"] = len(template.Lines)
		out["buttons"] = len(template.Buttons)
		out["has_image_url"] = template.ImageURL != ""
		out["has_external_url"] = template.ExternalURL != ""
	}
	walk := func(n *bloks.BloksTreeNode) map[string]any {
		ws := &walkStats{components: map[string]int{}, attrKeys: map[string]int{}, stringAttr: map[string]int{}}
		ws.node(n)
		return map[string]any{"nodes": ws.nodes, "components": top(ws.components, 40), "attr_keys": top(ws.attrKeys, 60), "string_attrs": top(ws.stringAttr, 40)}
	}
	p := bundle.Layout.Payload
	out["tree"] = walk(p.Tree)
	if len(p.Templates) > 0 {
		templates := map[string]any{}
		for id, node := range p.Templates {
			if len(templates) < 10 {
				node := node
				templates[string(id)] = walk(&node)
			}
		}
		out["templates"] = templates
	}
	var embedded []any
	for _, e := range p.Embedded {
		if len(embedded) < 10 {
			embedded = append(embedded, walk(e.Contents.Layout.Payload.Tree))
		}
	}
	out["embedded"] = embedded
	out["variables"] = len(p.Variables)
	out["values"] = len(p.Values)
	out["scripts"] = len(p.Scripts)
	return out
}

// DescribeDataclass describes every template in an XMA dataclass.
func DescribeDataclass(dataclass string) map[string]any {
	dc := gjson.Parse(dataclass)
	out := map[string]any{"typename": dc.Get("content.__typename").String(), "len": len(dataclass)}
	if single := dc.Get("content.custom_template_data.payload"); single.Exists() {
		out["single"] = Describe(single)
	}
	var items []any
	dc.Get("content.list").ForEach(func(_, item gjson.Result) bool {
		items = append(items, Describe(item.Get("custom_template_data.payload")))
		return len(items) < 10
	})
	if items != nil {
		out["list"] = items
	}
	return out
}
