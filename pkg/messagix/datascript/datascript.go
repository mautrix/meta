// Package datascript decodes the Lightspeed datascript programs that the native Messenger apps
// receive on the database 1 DGW stream into the same LS tables the web decoder in
// pkg/messagix/lightspeed produces.
package datascript

import (
	"slices"

	"go.mau.fi/mautrix-meta/pkg/instameow/thrift"
	dsthrift "go.mau.fi/mautrix-meta/pkg/instameow/thrift/datascript"
)

const (
	opBinaryOperation = 51
	opCallProcedure   = 86
	opEndCall         = 87
	opPushRegister    = 90
	opSetRegister     = 91
	opPushArguments   = 114
	opEnterProcedure  = 121

	currentCursorRegister = 1
	cursorRegister        = 2

	executeFirstBlockForSyncTransactionV4 = 8411575365133207526
)

// procedure is a native stored procedure. params has one letter per parameter from its signature
// in the APK: i and l are the native app's two integer types (i holds flags, enums and counters, l
// holds IDs and timestamps), d is a double and s is a string. Upper case means the parameter is
// declared non-null.
type procedure struct {
	table  string
	params string
}

type call struct {
	procedure procedure
	args      []any
}

// Register is a register reference passed as a literal argument. It never fills a parameter.
type Register int8

// computed is a value the client computes while running the program, like the ID it allocates for
// a new attachment CTA. It only fills arguments that no table field reads.
type computed struct{}

// Program is a decoded native mailbox push.
type Program struct {
	calls []call

	// Procedures lists every procedure the push called, in call order.
	Procedures []int64
	// Unresolved lists mapped procedures whose arguments couldn't be matched to their parameters.
	Unresolved []int64
	// Unknown lists procedures that are neither mapped nor ignored.
	Unknown []int64
	// SequenceIDs are the mailbox sequence IDs the push upserts. Web uses the same sequence.
	SequenceIDs []int64
	// NextCursor is the cursor to resume the stream from after this push.
	NextCursor    string
	CurrentCursor string
}

// Complete reports whether every procedure in the push was decoded and it carries a cursor.
func (p *Program) Complete() bool {
	return len(p.Unresolved) == 0 && len(p.Unknown) == 0 && p.NextCursor != ""
}

// HasChanges reports whether the push touched anything beyond client bookkeeping.
func (p *Program) HasChanges() bool {
	return len(p.calls) > 0 || len(p.Unresolved) > 0 || len(p.Unknown) > 0
}

// Parse decodes a thrift-compact datascript program.
//
// Op 114 [k, v1..vm] pushes vm..v1 and then k nulls as arguments for the next call. Op 86 [id,
// literals...] calls a procedure with its literals reversed; some calls also take the arguments
// pushed before them. Calls that read registers are matched against the stack: 91 [r, v] sets a
// register and 91 [r] pops into one, 90 [r, v1..vn] pushes vn..v1 and then the register, and 51
// replaces the top two values with a computed one. Any other op ends the run of arguments.
func Parse(payload []byte) (*Program, error) {
	var program dsthrift.Program
	if err := thrift.Unmarshal(payload, &program); err != nil {
		return nil, err
	}
	p := &Program{}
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
			case opSetRegister:
				reg, ok := value(nthArgument(op.Arguments, 0)).(int64)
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
				registers[reg] = value(op.Arguments[1])
			case opPushArguments:
				if len(op.Arguments) < 2 {
					continue
				}
				nulls, _ := value(op.Arguments[0]).(int64)
				vals := values(op.Arguments[1:])
				slices.Reverse(vals)
				vals = append(vals, make([]any, nulls)...)
				frame = append(frame, vals...)
				stack = append(stack, vals...)
			case opPushRegister:
				reg, ok := value(nthArgument(op.Arguments, 0)).(int64)
				if !ok {
					stack = nil
					continue
				}
				vals := values(op.Arguments[1:])
				slices.Reverse(vals)
				stack = append(stack, vals...)
				if val, known := registers[reg]; known {
					stack = append(stack, val)
				} else {
					stack = append(stack, computed{})
				}
			case opBinaryOperation:
				if len(stack) >= 2 {
					stack = append(stack[:len(stack)-2], computed{})
				} else {
					stack = nil
				}
			case opEndCall:
			case opEnterProcedure:
				if id, _ := value(nthArgument(op.Arguments, 0)).(int64); id == executeFirstBlockForSyncTransactionV4 {
					if next, ok := registers[cursorRegister].(string); ok {
						p.CurrentCursor, _ = registers[currentCursorRegister].(string)
						p.NextCursor = next
					} else if next, ok := registers[currentCursorRegister].(string); ok {
						p.CurrentCursor = ""
						p.NextCursor = next
					}
				}
				stack = nil
				clear(registers)
			case opCallProcedure:
				p.call(values(op.Arguments), frame, stack)
				frame = nil
				stack = nil
				clear(registers)
			default:
				stack = nil
				clear(registers)
			}
		}
	}
	return p, nil
}

func (p *Program) call(args, frame, stack []any) {
	if len(args) == 0 {
		return
	}
	id, _ := args[0].(int64)
	if !slices.Contains(p.Procedures, id) {
		p.Procedures = append(p.Procedures, id)
	}
	if id == upsertSequenceID {
		if resolved := sequenceProcedure.resolve(frame, stack, args[1:]); resolved != nil {
			p.SequenceIDs = append(p.SequenceIDs, resolved[0].(int64))
		} else {
			p.Unresolved = append(p.Unresolved, id)
		}
	} else if proc, ok := procedures[id]; ok {
		if resolved := proc.resolve(frame, stack, args[1:]); resolved != nil {
			p.calls = append(p.calls, call{procedure: proc, args: resolved})
		} else if _, ignored := ignoredProcedures[id]; !ignored {
			p.Unresolved = append(p.Unresolved, id)
		}
	} else if _, ignored := ignoredProcedures[id]; !ignored && !slices.Contains(p.Unknown, id) {
		p.Unknown = append(p.Unknown, id)
	}
}

// resolve finds a call's arguments: its literals, optionally after the pushed arguments, or the
// register-aware stack for calls whose arguments the client computes. The first layout that
// matches the procedure's signature wins.
func (p procedure) resolve(frame, stack, literals []any) []any {
	reversed := slices.Clone(literals)
	slices.Reverse(reversed)
	candidates := [][]any{reversed}
	if len(literals) > 0 {
		candidates = append(candidates, reversed[1:])
		if len(frame) > 0 {
			candidates = append(candidates, slices.Concat(frame, reversed))
			if frame[0] == nil {
				candidates = append(candidates, slices.Concat(frame[1:], reversed))
			}
			candidates = append(candidates, slices.Concat(reversed, frame))
		}
	} else if len(frame) > 0 {
		candidates = append(candidates, frame)
		if frame[0] == nil {
			candidates = append(candidates, frame[1:])
		}
	}
	if len(stack) > 0 {
		candidates = append(candidates, slices.Concat(stack, reversed))
		if stack[0] == nil {
			candidates = append(candidates, slices.Concat(stack[1:], reversed))
		}
	}
	for _, args := range candidates {
		if p.accepts(args) {
			return args
		}
	}
	return nil
}

func nthArgument(args []*dsthrift.Value, n int) *dsthrift.Value {
	if n < len(args) {
		return args[n]
	}
	return nil
}

func value(val *dsthrift.Value) any {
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
		return Register(*val.RegisterValue)
	case val.JSONValue != nil:
		return string(val.JSONValue)
	default:
		return nil
	}
}

func values(vals []*dsthrift.Value) []any {
	out := make([]any, len(vals))
	for i, val := range vals {
		out[i] = value(val)
	}
	return out
}
