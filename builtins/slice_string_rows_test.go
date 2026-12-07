package builtins

import (
	"strconv"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestSliceScalarStringRows(t *testing.T) {
	session := NewSession(NewRegistry(), NoHost())
	ctx := newTestExecutionForSession(session)
	rows := types.NewList([]types.Value{
		types.NewStr("abc"),
		types.NewStr("é\xff界"),
		types.NewStr("\xff\x80x"),
	})
	for _, test := range []struct {
		name  string
		rows  types.Value
		index int64
		want  types.Result
	}{
		{"first", rows, 1, types.Ok(types.NewList([]types.Value{types.NewStr("a"), types.NewStr("é"), types.NewStr("\xff")}))},
		{"middle", rows, 2, types.Ok(types.NewList([]types.Value{types.NewStr("b"), types.NewStr("\xff"), types.NewStr("\x80")}))},
		{"last", rows, 3, types.Ok(types.NewList([]types.Value{types.NewStr("c"), types.NewStr("界"), types.NewStr("x")}))},
		{"zero", rows, 0, types.Err(types.E_RANGE)},
		{"past multibyte row", types.NewList([]types.Value{types.NewStr("é界")}), 3, types.Err(types.E_RANGE)},
		{"empty row", types.NewList([]types.Value{types.NewStr("")}), 1, types.Err(types.E_RANGE)},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, ok := session.CallByNameWithExecution("slice", ctx, []types.Value{test.rows, types.NewInt(test.index)})
			if !ok || result.Flow != test.want.Flow || result.Error != test.want.Error || !strictEqual(result.Val, test.want.Val) {
				t.Fatalf("slice returned %+v, want %+v", result, test.want)
			}
		})
	}
}

func BenchmarkSliceScalarStringRows(b *testing.B) {
	session := NewSession(NewRegistry(), NoHost())
	ctx := newTestExecutionForSession(session)
	for _, size := range []int{64, 4096, 32768} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			row := types.NewStr("é" + strings.Repeat("x", size-len("é")))
			rows := make([]types.Value, 16)
			for i := range rows {
				rows[i] = row
			}
			args := []types.Value{types.NewList(rows), types.NewInt(1)}
			b.ReportAllocs()
			for b.Loop() {
				result, ok := session.CallByNameWithExecution("slice", ctx, args)
				if !ok || !result.IsNormal() || result.Val.Len() != len(rows) {
					b.Fatalf("slice returned %+v", result)
				}
				for i := 1; i <= len(rows); i++ {
					if got := result.Val.Get(i).Str(); got != "é" {
						b.Fatalf("slice row %d = %q, want %q", i, got, "é")
					}
				}
			}
		})
	}
}
