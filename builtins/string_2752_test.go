package builtins

import (
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestNumericBinaryBytes(t *testing.T) {
	ctx := newTestExecution()
	for raw, want := range map[string]string{"": "", "A~00~ff!": "A\x00\xff!", "é": "é", "~7E": "~", strings.Repeat("x", 1664): strings.Repeat("x", 1664)} {
		got := builtinDecodeBinary(ctx, []types.Value{types.NewStr(raw), types.NewInt(1)})
		items := make([]types.Value, len(want))
		for i := 0; i < len(want); i++ {
			items[i] = types.NewInt(int64(want[i]))
		}
		ref := types.NewList(items)
		if !got.IsNormal() || !got.Val.Equal(ref) || types.ValueBytes(got.Val) != types.ValueBytes(ref) {
			t.Fatalf("decode %q: %+v", raw, got)
		}
	}
	if got := builtinDecodeBinary(ctx, []types.Value{types.NewStr("abc~xz"), types.NewInt(1)}); got.Error != types.E_INVARG {
		t.Fatal(got)
	}
}

func BenchmarkNumericBinaryBytes(b *testing.B) {
	ctx := newTestExecution()
	args := []types.Value{types.NewStr(strings.Repeat("abcdefghijklmnopqrstuvwxyz", 64)), types.NewInt(1)}
	for b.Loop() {
		builtinDecodeBinary(ctx, args)
	}
}
