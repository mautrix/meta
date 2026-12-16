package datascript

import (
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"sort"
	"strings"

	"go.mau.fi/mautrix-meta/pkg/messagix/table"
)

func DescribeValue(v any) map[string]any {
	out := map[string]any{"type": fmt.Sprintf("%T", v)}
	switch val := v.(type) {
	case nil:
	case string:
		out["len"] = len(val)
		if i := strings.Index(val, "://"); i > 0 && i < 16 {
			out["scheme"] = val[:i]
			if u, err := url.Parse(val); err == nil {
				out["host"] = u.Host
			}
		}
		trimmed := strings.TrimSpace(val)
		if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
			var parsed any
			if json.Unmarshal([]byte(trimmed), &parsed) == nil {
				out["json"] = describeJSON(parsed)
			}
		}
	case int64:
		if val > -1000000 && val < 1000000 {
			out["value"] = val
		} else {
			out["nonzero"] = true
		}
	case bool:
		out["value"] = val
	case float64:
		out["nonzero"] = val != 0
	case []byte:
		out["len"] = len(val)
	default:
		rv := reflect.ValueOf(v)
		switch rv.Kind() {
		case reflect.Slice, reflect.Map:
			out["len"] = rv.Len()
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			if n := rv.Int(); n > -1000000 && n < 1000000 {
				out["value"] = n
			} else {
				out["nonzero"] = true
			}
		case reflect.String:
			return DescribeValue(rv.String())
		}
	}
	return out
}

func describeJSON(v any) any {
	switch val := v.(type) {
	case map[string]any:
		keys := make(map[string]any, len(val))
		for k, inner := range val {
			switch innerVal := inner.(type) {
			case map[string]any:
				sub := make([]string, 0, len(innerVal))
				for sk := range innerVal {
					sub = append(sub, sk)
				}
				sort.Strings(sub)
				keys[k] = sub
			case string:
				keys[k] = fmt.Sprintf("string(%d)", len(innerVal))
			default:
				keys[k] = fmt.Sprintf("%T", inner)
			}
		}
		return keys
	case []any:
		return fmt.Sprintf("array(%d)", len(val))
	default:
		return fmt.Sprintf("%T", v)
	}
}

func (p *Program) XMACallShapes(messageID string) [][]map[string]any {
	var shapes [][]map[string]any
	for _, c := range p.calls {
		if c.procedure.table != "LSInsertXmaAttachment" {
			continue
		}
		if len(c.args) <= 30 {
			continue
		}
		if id, _ := c.args[30].(string); id != messageID {
			continue
		}
		args := make([]map[string]any, 0, len(c.args))
		for i, arg := range c.args {
			if arg == nil {
				continue
			}
			desc := DescribeValue(arg)
			desc["i"] = i
			args = append(args, desc)
		}
		shapes = append(shapes, args)
	}
	return shapes
}

func DescribeRow(row any) []map[string]any {
	rv := reflect.ValueOf(row)
	if rv.Kind() == reflect.Pointer {
		rv = rv.Elem()
	}
	rt := rv.Type()
	var out []map[string]any
	for i := 0; i < rt.NumField(); i++ {
		f := rv.Field(i)
		if f.IsZero() {
			continue
		}
		if rt.Field(i).Name == "Unrecognized" {
			for _, k := range f.MapKeys() {
				desc := DescribeValue(f.MapIndex(k).Interface())
				desc["web_index"] = k.Interface()
				desc["field"] = "Unrecognized"
				out = append(out, desc)
			}
			continue
		}
		desc := DescribeValue(f.Interface())
		desc["field"] = rt.Field(i).Name
		desc["web_index"] = rt.Field(i).Tag.Get("index")
		desc["dsindex"] = rt.Field(i).Tag.Get("dsindex")
		out = append(out, desc)
	}
	return out
}

func DescribeItems(items []*table.LSInsertAttachmentItem) [][]map[string]any {
	out := make([][]map[string]any, 0, len(items))
	for _, item := range items {
		if len(out) == 10 {
			break
		}
		out = append(out, DescribeRow(item))
	}
	return out
}
