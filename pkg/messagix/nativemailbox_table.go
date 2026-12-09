package messagix

import (
	"context"
	"errors"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/rs/zerolog"

	"go.mau.fi/mautrix-meta/pkg/instameow/thrift"
	"go.mau.fi/mautrix-meta/pkg/instameow/thrift/datascript"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
)

const (
	datascriptOpBinaryOperation = 51
	datascriptOpCallProcedure   = 86
	datascriptOpEndCall         = 87
	datascriptOpPushRegister    = 90
	datascriptOpSetRegister     = 91
	datascriptOpPushArguments   = 114
	datascriptCursorRegister    = 2
)

type nativeMailboxProcedure struct {
	table   string
	params  string
	indexes []int16
}

type nativeMailboxCall struct {
	procedure *nativeMailboxProcedure
	args      []any
}

type datascriptRegister int8

// datascriptUnknown is a value the client computes while running the program, like the ID it
// allocates for a new attachment CTA. It only satisfies parameters that aren't mapped to a column.
type datascriptUnknown struct{}

func nativeMailboxParamAccepts(param string, arg any) bool {
	typ, nullability, _ := strings.Cut(param, "-")
	switch arg.(type) {
	case nil:
		return nullability != "nn"
	case int64:
		return typ == "0" || typ == "1"
	case float64:
		return typ == "2"
	case string:
		return typ == "3"
	default:
		return false
	}
}

func (p *nativeMailboxProcedure) accepts(args []any) bool {
	params := strings.Split(p.params, ",")
	if len(params) != len(args) {
		return false
	}
	for i, param := range params {
		if _, unknown := args[i].(datascriptUnknown); unknown {
			if i >= len(p.indexes) || p.indexes[i] >= 0 {
				return false
			}
		} else if !nativeMailboxParamAccepts(param, args[i]) {
			return false
		}
	}
	return true
}

// resolve finds the procedure's arguments. Most calls take literals and the values pushed with
// datascriptOpPushArguments since the previous call. Calls that also read registers are matched
// against the stack, which only holds values pushed since the last operation that isn't modelled.
func (p *nativeMailboxProcedure) resolve(frame, stack, literals []any) []any {
	reversed := slices.Clone(literals)
	slices.Reverse(reversed)
	candidates := [][]any{reversed}
	if len(literals) > 0 {
		candidates = append(candidates, reversed[1:])
		if len(frame) > 0 {
			candidates = append(candidates, slices.Concat(frame, reversed), slices.Concat(reversed, frame))
		}
	} else if len(frame) > 0 {
		candidates = append(candidates, frame)
	}
	for _, args := range candidates {
		if p.accepts(args) {
			return args
		}
	}
	if len(stack) > 0 {
		if args := slices.Concat(stack, reversed); p.accepts(args) {
			return args
		}
	}
	return nil
}

func datascriptValue(val *datascript.Value) any {
	switch {
	case val == nil:
		return nil
	case val.Int32Value != nil:
		return int64(*val.Int32Value)
	case val.Int64Value != nil:
		return *val.Int64Value
	case val.StringValue != nil:
		return string(val.StringValue)
	case val.DoubleValue != nil:
		return *val.DoubleValue
	case val.RegisterValue != nil:
		return datascriptRegister(*val.RegisterValue)
	case val.JSONValue != nil:
		return string(val.JSONValue)
	default:
		return nil
	}
}

func datascriptValues(vals []*datascript.Value) []any {
	out := make([]any, len(vals))
	for i, val := range vals {
		out[i] = datascriptValue(val)
	}
	return out
}

type nativeMailboxPush struct {
	calls       []nativeMailboxCall
	procedures  []int64
	unresolved  []int64
	unknown     []int64
	sequenceIDs []int64
	nextCursor  string
	covered     bool
}

func (push *nativeMailboxPush) complete() bool {
	return len(push.unresolved) == 0 && len(push.unknown) == 0 && push.nextCursor != ""
}

func (push *nativeMailboxPush) dropped() bool {
	return !push.complete() && (len(push.calls) > 0 || len(push.unresolved) > 0 || len(push.unknown) > 0)
}

func parseNativeMailboxPush(payload []byte) (*nativeMailboxPush, error) {
	var program datascript.Program
	if err := thrift.Unmarshal(payload, &program); err != nil {
		return nil, err
	}
	push := &nativeMailboxPush{}
	var frame, stack []any
	registers := make(map[int64]any)
	for _, block := range program.Blocks {
		if block == nil {
			continue
		}
		for _, op := range block.Ops {
			if op == nil {
				continue
			}
			switch op.Code {
			case datascriptOpSetRegister:
				reg, ok := datascriptValue(nthArgument(op.Arguments, 0)).(int64)
				if !ok {
					stack = nil
					clear(registers)
					continue
				}
				if len(op.Arguments) == 1 {
					if len(stack) > 0 {
						registers[reg] = stack[len(stack)-1]
						stack = stack[:len(stack)-1]
					} else {
						delete(registers, reg)
					}
					continue
				}
				registers[reg] = datascriptValue(op.Arguments[1])
				if len(op.Arguments) == 2 && reg == datascriptCursorRegister {
					push.nextCursor, _ = registers[reg].(string)
				}
			case datascriptOpPushArguments:
				if len(op.Arguments) < 2 {
					continue
				}
				nulls, _ := datascriptValue(op.Arguments[0]).(int64)
				vals := datascriptValues(op.Arguments[1:])
				slices.Reverse(vals)
				vals = append(vals, make([]any, nulls)...)
				frame = append(frame, vals...)
				stack = append(stack, vals...)
			case datascriptOpPushRegister:
				reg, ok := datascriptValue(nthArgument(op.Arguments, 0)).(int64)
				if !ok {
					stack = nil
					continue
				}
				vals := datascriptValues(op.Arguments[1:])
				slices.Reverse(vals)
				stack = append(stack, vals...)
				if val, known := registers[reg]; known {
					stack = append(stack, val)
				} else {
					stack = append(stack, datascriptUnknown{})
				}
			case datascriptOpBinaryOperation:
				if len(stack) >= 2 {
					stack = append(stack[:len(stack)-2], datascriptUnknown{})
				} else {
					stack = nil
				}
			case datascriptOpEndCall:
			case datascriptOpCallProcedure:
				args := datascriptValues(op.Arguments)
				if len(args) == 0 {
					continue
				}
				id, _ := args[0].(int64)
				if !slices.Contains(push.procedures, id) {
					push.procedures = append(push.procedures, id)
				}
				if id == nativeMailboxUpsertSequenceID {
					if resolved := nativeMailboxSequenceProcedure.resolve(frame, stack, args[1:]); resolved != nil {
						push.sequenceIDs = append(push.sequenceIDs, resolved[0].(int64))
					} else {
						push.unresolved = append(push.unresolved, id)
					}
				} else if proc, ok := nativeMailboxProcedures[id]; ok {
					if resolved := proc.resolve(frame, stack, args[1:]); resolved != nil {
						push.calls = append(push.calls, nativeMailboxCall{procedure: proc, args: resolved})
					} else {
						push.unresolved = append(push.unresolved, id)
					}
				} else if _, ignored := nativeMailboxIgnoredProcedures[id]; !ignored && !slices.Contains(push.unknown, id) {
					push.unknown = append(push.unknown, id)
				}
				frame = nil
				stack = nil
				clear(registers)
			default:
				stack = nil
				clear(registers)
			}
		}
	}
	return push, nil
}

func nthArgument(args []*datascript.Value, n int) *datascript.Value {
	if n < len(args) {
		return args[n]
	}
	return nil
}

func nativeMailboxNextCursor(payload []byte) (string, error) {
	push, err := parseNativeMailboxPush(payload)
	if err != nil {
		return "", err
	} else if push.nextCursor == "" {
		return "", errors.New("no next cursor in native mailbox payload")
	}
	return push.nextCursor, nil
}

var nativeMailboxFieldIndexes sync.Map

func lsFieldIndexes(typ reflect.Type) map[int16]int {
	if cached, ok := nativeMailboxFieldIndexes.Load(typ); ok {
		return cached.(map[int16]int)
	}
	indexes := make(map[int16]int)
	for i := range typ.NumField() {
		tag := typ.Field(i).Tag.Get("index")
		if tag == "" || typ.Field(i).Tag.Get("conditionField") != "" {
			continue
		}
		if index, err := strconv.ParseInt(tag, 10, 16); err == nil {
			indexes[int16(index)] = i
		}
	}
	nativeMailboxFieldIndexes.Store(typ, indexes)
	return indexes
}

func setNativeMailboxField(field reflect.Value, val any) bool {
	if field.Kind() == reflect.Pointer {
		ptr := reflect.New(field.Type().Elem())
		if !setNativeMailboxField(ptr.Elem(), val) {
			return false
		}
		field.Set(ptr)
		return true
	}
	switch field.Kind() {
	case reflect.String:
		str, ok := val.(string)
		if ok {
			field.SetString(str)
		}
		return ok
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		switch typed := val.(type) {
		case int64:
			field.SetInt(typed)
		case float64:
			field.SetInt(int64(typed))
		default:
			return false
		}
	case reflect.Bool:
		typed, ok := val.(int64)
		if ok {
			field.SetBool(typed != 0)
		}
		return ok
	case reflect.Float32, reflect.Float64:
		switch typed := val.(type) {
		case float64:
			field.SetFloat(typed)
		case int64:
			field.SetFloat(float64(typed))
		default:
			return false
		}
	case reflect.Interface:
		field.Set(reflect.ValueOf(val))
	default:
		return false
	}
	return true
}

func (push *nativeMailboxPush) table() (tbl *table.LSTable, rows int) {
	tbl = &table.LSTable{}
	tblVal := reflect.ValueOf(tbl).Elem()
	for _, call := range push.calls {
		list := tblVal.FieldByName(call.procedure.table)
		if !list.IsValid() {
			continue
		}
		row := reflect.New(list.Type().Elem().Elem())
		fields := lsFieldIndexes(row.Elem().Type())
		for i, index := range call.procedure.indexes {
			fieldIndex, ok := fields[index]
			if index < 0 || !ok || call.args[i] == nil {
				continue
			}
			setNativeMailboxField(row.Elem().Field(fieldIndex), call.args[i])
		}
		list.Set(reflect.Append(list, row))
		rows++
	}
	for _, cta := range tbl.LSInsertAttachmentCta {
		cta.ActionUrl = nativeMailboxWebActionURL(cta.ActionUrl)
	}
	return tbl, rows
}

// nativeMailboxWebActionURL rewrites the native app's external link CTA
// (fbrpc://nativethirdparty/f?target_url=...) into the l.php link web sends, which is what the
// message converter recognizes as a URL preview.
func nativeMailboxWebActionURL(actionURL string) string {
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

// hasAdminMessage reports admin messages whose side effects the native push may not carry, like a
// group photo change. Poll admin messages are fine: the push has the poll rows that describe them.
func hasAdminMessage(tbl *table.LSTable) bool {
	pollMessages := make(map[string]struct{})
	for _, poll := range tbl.LSAddPollForThread {
		pollMessages[poll.LastUpdateMessageID] = struct{}{}
	}
	for _, summary := range tbl.LSUpdatePollAdminMessageSummary {
		pollMessages[summary.MessageID] = struct{}{}
	}
	isUnexplained := func(id string, admin bool) bool {
		_, isPoll := pollMessages[id]
		return admin && !isPoll
	}
	for _, msg := range tbl.LSInsertMessage {
		if isUnexplained(msg.MessageId, msg.IsAdminMessage) {
			return true
		}
	}
	for _, msg := range tbl.LSUpsertMessage {
		if isUnexplained(msg.MessageId, msg.IsAdminMessage) {
			return true
		}
	}
	for _, msg := range tbl.LSDeleteThenInsertMessage {
		if isUnexplained(msg.MessageId, msg.IsAdminMessage) {
			return true
		}
	}
	return false
}

func (c *Client) handleNativeMailboxFrame(ctx context.Context, frame []byte) (*nativeMailboxPush, error) {
	resp, ok := parseNativeMailboxResponse(frame)
	if !ok {
		return nil, errors.New("invalid native mailbox response")
	}
	return c.handleNativeMailboxPayload(ctx, resp.PayloadBytes())
}

func (c *Client) handleNativeMailboxPayload(ctx context.Context, payload []byte) (*nativeMailboxPush, error) {
	if len(payload) == 0 {
		return &nativeMailboxPush{covered: true}, nil
	}
	push, err := parseNativeMailboxPush(payload)
	if err != nil {
		return nil, err
	}
	tbl, rows := push.table()
	complete := push.complete()
	push.covered = complete && !hasAdminMessage(tbl)
	c.nativeMailbox.notePush(push)
	zerolog.Ctx(ctx).Debug().
		Int("payload_bytes", len(payload)).
		Ints64("procedures", push.procedures).
		Ints64("sequence_ids", push.sequenceIDs).
		Int("rows", rows).
		Ints64("unresolved", push.unresolved).
		Ints64("unknown", push.unknown).
		Bool("covered", push.covered).
		Msg("Received native mailbox push")
	if complete && rows > 0 {
		c.HandleEvent(ctx, tbl)
	}
	return push, nil
}
