package datascript

import (
	"net/url"
	"reflect"
	"strconv"
	"sync"

	"go.mau.fi/mautrix-meta/pkg/messagix/table"
)

var argumentFields sync.Map

// fieldsByArgument maps a native argument position to the index of the struct field with that
// dsindex tag.
func fieldsByArgument(typ reflect.Type) map[int]int {
	if cached, ok := argumentFields.Load(typ); ok {
		return cached.(map[int]int)
	}
	fields := make(map[int]int)
	for i := range typ.NumField() {
		pos, err := strconv.Atoi(typ.Field(i).Tag.Get("dsindex"))
		if err == nil {
			fields[pos] = i
		}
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

// accepts checks args against the procedure's signature. A register never fills a parameter, and
// a computed value only fills one that no table field reads.
func (p procedure) accepts(args []any) bool {
	if len(args) != len(p.params) {
		return false
	}
	var fields map[int]int
	if typ := rowType(p.table); typ != nil {
		fields = fieldsByArgument(typ)
	}
	for i, arg := range args {
		if _, ok := arg.(computed); ok {
			if _, mapped := fields[i]; mapped || fields == nil {
				return false
			}
		} else if !paramAccepts(p.params[i], arg) {
			return false
		}
	}
	return true
}

func paramAccepts(param byte, arg any) bool {
	switch arg.(type) {
	case nil:
		return param >= 'a'
	case int64:
		return param|0x20 == 'i' || param|0x20 == 'l'
	case float64:
		return param|0x20 == 'd'
	case string:
		return param|0x20 == 's'
	default:
		return false
	}
}

// kindAccepts reports whether a field of the given kind can hold arg. Some native string
// parameters land on fields web sends as integers; setField skips those values.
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
	if !kindAccepts(field.Kind(), val) {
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
				setField(row.Elem().Field(field), call.args[pos])
			}
		}
		list.Set(reflect.Append(list, row))
		rows++
	}
	for _, cta := range tbl.LSInsertAttachmentCta {
		cta.ActionUrl = webActionURL(cta.ActionUrl)
	}
	for _, item := range tbl.LSInsertAttachmentItem {
		item.DefaultActionUrl = webActionURL(item.DefaultActionUrl)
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
