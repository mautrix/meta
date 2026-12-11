package datascript

import (
	"slices"
	"testing"
)

func TestProceduresMatchTables(t *testing.T) {
	for id, proc := range procedures {
		typ := rowType(proc.table)
		if typ == nil {
			t.Errorf("%d: %s isn't an LSTable field", id, proc.table)
			continue
		}
		for pos := range fieldsByArgument(typ) {
			if pos >= len(proc.params) {
				t.Errorf("%d: %s has dsindex %d but the procedure takes %d arguments", id, proc.table, pos, len(proc.params))
			}
		}
	}
}

func TestResolveRejectsNullInNonNullParameter(t *testing.T) {
	proc := procedure{params: "Ll"}
	args := proc.resolve([]any{nil}, nil, []any{int64(9)})
	if !slices.Equal(args, []any{int64(9), nil}) {
		t.Fatalf("resolved %v, want [9 <nil>]", args)
	}
}

func TestStringInIntegerFieldIsSkipped(t *testing.T) {
	proc := procedures[916629532986275010]
	args := make([]any, len(proc.params))
	for i, param := range []byte(proc.params) {
		switch param {
		case 'I', 'L':
			args[i] = int64(1)
		case 'S':
			args[i] = "x"
		}
	}
	args[4] = "https://example.com/video.mp4"
	args[39] = "1"
	literals := slices.Clone(args)
	slices.Reverse(literals)
	resolved := proc.resolve(nil, nil, literals)
	if resolved == nil {
		t.Fatal("call didn't resolve")
	}
	tbl, rows := (&Program{calls: []call{{procedure: proc, args: resolved}}}).Table()
	if rows != 1 {
		t.Fatalf("got %d rows, want 1", rows)
	}
	xma := tbl.LSInsertXmaAttachment[0]
	if xma.PlayableUrl != "https://example.com/video.mp4" || xma.DefaultCtaType != 0 {
		t.Fatalf("got PlayableUrl %q and DefaultCtaType %d", xma.PlayableUrl, xma.DefaultCtaType)
	}
}
