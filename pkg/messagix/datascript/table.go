package datascript

import (
	"net/url"
	"reflect"
	"strconv"
	"sync"

	"go.mau.fi/mautrix-meta/pkg/messagix/table"
)

type fieldInfo struct {
	index int
	kind  reflect.Kind
}

var argumentFields sync.Map

// fieldsByArgument maps a native argument position to the struct field with that dsindex tag.
func fieldsByArgument(typ reflect.Type) map[int]fieldInfo {
	if cached, ok := argumentFields.Load(typ); ok {
		return cached.(map[int]fieldInfo)
	}
	fields := make(map[int]fieldInfo)
	for i := range typ.NumField() {
		field := typ.Field(i)
		pos, err := strconv.Atoi(field.Tag.Get("dsindex"))
		if err != nil {
			continue
		}
		kind := field.Type.Kind()
		if kind == reflect.Pointer {
			kind = field.Type.Elem().Kind()
		}
		fields[pos] = fieldInfo{index: i, kind: kind}
	}
	argumentFields.Store(typ, fields)
	return fields
}

var lsTableType = reflect.TypeFor[table.LSTable]()

func rowType(tableName string) reflect.Type {
	field, ok := lsTableType.FieldByName(tableName)
	if !ok {
		return nil
	}
	return field.Type.Elem().Elem()
}

// accepts checks that args has the procedure's argument count and that every argument a table
// field reads has a type that field can hold.
func (p procedure) accepts(args []any) bool {
	if len(args) != p.args {
		return false
	}
	typ := rowType(p.table)
	if typ == nil {
		return false
	}
	fields := fieldsByArgument(typ)
	for i, arg := range args {
		field, mapped := fields[i]
		switch arg.(type) {
		case Register:
			return false
		case computed:
			if mapped {
				return false
			}
		default:
			if mapped && !kindAccepts(field.kind, arg) {
				return false
			}
		}
	}
	return true
}

func kindAccepts(kind reflect.Kind, arg any) bool {
	switch arg.(type) {
	case nil:
		return true
	case string:
		return kind == reflect.String || kind == reflect.Interface
	case int64:
		switch kind {
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Bool, reflect.Float32, reflect.Float64, reflect.Interface:
			return true
		}
	case float64:
		switch kind {
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Float32, reflect.Float64, reflect.Interface:
			return true
		}
	}
	return false
}

func setField(field reflect.Value, val any) {
	if field.Kind() == reflect.Pointer {
		ptr := reflect.New(field.Type().Elem())
		setField(ptr.Elem(), val)
		field.Set(ptr)
		return
	}
	switch typed := val.(type) {
	case string:
		if field.Kind() == reflect.Interface {
			field.Set(reflect.ValueOf(typed))
		} else {
			field.SetString(typed)
		}
	case int64:
		switch field.Kind() {
		case reflect.Bool:
			field.SetBool(typed != 0)
		case reflect.Float32, reflect.Float64:
			field.SetFloat(float64(typed))
		case reflect.Interface:
			field.Set(reflect.ValueOf(typed))
		default:
			field.SetInt(typed)
		}
	case float64:
		switch field.Kind() {
		case reflect.Float32, reflect.Float64:
			field.SetFloat(typed)
		case reflect.Interface:
			field.Set(reflect.ValueOf(typed))
		default:
			field.SetInt(int64(typed))
		}
	}
}

// Table builds the LS table rows from the push's decoded calls.
func (p *Program) Table() (tbl *table.LSTable, rows int) {
	tbl = &table.LSTable{}
	tblVal := reflect.ValueOf(tbl).Elem()
	for _, call := range p.calls {
		list := tblVal.FieldByName(call.procedure.table)
		if !list.IsValid() {
			continue
		}
		row := reflect.New(list.Type().Elem().Elem())
		for pos, field := range fieldsByArgument(row.Elem().Type()) {
			if pos < len(call.args) && call.args[pos] != nil {
				setField(row.Elem().Field(field.index), call.args[pos])
			}
		}
		list.Set(reflect.Append(list, row))
		rows++
	}
	for _, cta := range tbl.LSInsertAttachmentCta {
		cta.ActionUrl = webActionURL(cta.ActionUrl)
	}
	return tbl, rows
}

// webActionURL rewrites the native app's external link CTA (fbrpc://nativethirdparty/f?target_url=...)
// into the l.php link web sends, which is what the message converter recognizes as a URL preview.
func webActionURL(actionURL string) string {
	parsed, err := url.Parse(actionURL)
	if err != nil || parsed.Scheme != "fbrpc" || parsed.Host != "nativethirdparty" {
		return actionURL
	}
	target, err := url.Parse(parsed.Query().Get("target_url"))
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" {
		return actionURL
	}
	if query := target.Query(); query.Has("fbclid") {
		query.Del("fbclid")
		target.RawQuery = query.Encode()
	}
	return "https://l.facebook.com/l.php?u=" + url.QueryEscape(target.String())
}
