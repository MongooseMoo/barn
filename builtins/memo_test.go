package builtins

import (
	"math"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/internal/replay"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestBuiltinMemoDispatch(t *testing.T) {
	ctx := newTestExecution()
	call := func(name string, args ...types.Value) types.Value {
		t.Helper()
		r, ok := ctx.Session.CallByNameWithExecution(name, ctx, args)
		if !ok || r.Flow != types.FlowNormal {
			t.Fatalf("%s: %+v", name, r)
		}
		return r.Val
	}
	pos, neg := types.NewFloat(0), types.NewFloat(math.Copysign(0, -1))
	id, _ := ctx.Registry.GetID("sin")
	for _, arg := range []types.Value{pos, neg, pos} {
		v, ok := ctx.Session.TryUnaryWithExecution(id, ctx.Context, arg, ctx)
		if !ok || v != arg {
			t.Fatalf("sin(%x) = %x", math.Float64bits(arg.Float()), math.Float64bits(v.Float()))
		}
	}
	if v := call("call_function", types.NewStr("sin"), neg); v != neg || ctx.memo.next != 2 {
		t.Fatal("dynamic call did not reuse signed zero from unary dispatch")
	}
	if call("cos", pos).Float() != 1 {
		t.Fatal("reused another builtin's value")
	}
	if call("equal", types.NewInt(1), types.NewInt(1)).Int() != 1 ||
		call("equal", types.NewInt(1), types.NewFloat(1)).Int() != 0 {
		t.Fatal("reused a different argument type")
	}
	ctx.RuntimeOptions.PromoteNumbers = true
	if call("equal", types.NewInt(1), types.NewFloat(1)).Int() != 1 {
		t.Fatal("ignored changed numeric promotion")
	}
	args := []types.Value{types.NewStr("Apples")}
	call("reverse", args...)
	next := ctx.memo.next
	args[0] = types.NewStr("apples")
	if call("reverse", types.NewStr(strings.Clone("Apples"))).Str() != "selppA" || ctx.memo.next != next {
		t.Fatal("did not reuse equal bytes from independent storage")
	}
	if call("reverse", args...).Str() != "selppa" {
		t.Fatal("reused a borrowed argument slot or folded case")
	}
	list := func(n int64) types.Value {
		return types.NewList([]types.Value{types.NewInt(n), types.NewStr("x")})
	}
	call("reverse", list(4))
	next = ctx.memo.next
	if call("reverse", list(4)).Get(2).Int() != 4 || ctx.memo.next != next {
		t.Fatal("missed independently constructed list")
	}
	if call("reverse", list(5)).Get(2).Int() != 5 {
		t.Fatal("reused different list contents")
	}
	if call("listappend", list(5), pos).Get(1) != types.NewInt(5) ||
		call("listappend", list(5), pos, types.NewInt(0)).Get(1) != pos {
		t.Fatal("ignored argument count")
	}
}

func TestBuiltinMemoLimits(t *testing.T) {
	ctx := newTestExecution()
	list := types.NewList([]types.Value{types.NewInt(1)})
	args := []types.Value{list, types.NewInt(2)}
	check := func(want types.ErrorCode) {
		t.Helper()
		r, ok := ctx.Session.CallByNameWithExecution("listappend", ctx, args)
		if !ok || r.Error != want || (want == types.E_NONE) != (r.Flow == types.FlowNormal) {
			t.Fatalf("listappend: %+v, want %v", r, want)
		}
	}
	check(types.E_NONE)
	limits := &task.PendingServerOptions{MaxListValueBytes: 1, MaxConcatCatchable: true}
	ctx.Session.applyServerOptionsSnapshot(limits)
	check(types.E_QUOTA)
	if ctx.memo.next != 0 {
		t.Fatal("retained an exception")
	}
	ctx.ServerOptions = limits
	limits.MaxListValueBytes = 128
	check(types.E_NONE)
	limits.MaxListValueBytes = 1
	check(types.E_QUOTA)
}

func TestBuiltinMemoLifetime(t *testing.T) {
	ctx := newTestExecution()
	reverse, _ := ctx.Registry.Get("reverse")
	for _, v := range []types.Value{
		types.NewStr(strings.Repeat("a", 16*1024)),
		types.NewList([]types.Value{types.NewAnon(7)}),
		types.NewList([]types.Value{types.NewWaif(1, 2)}),
	} {
		if r := reverse(ctx, []types.Value{v}); r.Flow != types.FlowNormal || ctx.memo.next != 0 {
			t.Fatalf("unexpected result or retained value for %v", v.Type())
		}
	}
	ctx.ReplayTape = new(replay.Tape)
	reverse(ctx, []types.Value{types.NewStr("abc")})
	if ctx.memo.next != 0 {
		t.Fatal("memo active during replay")
	}
	ctx.ReplayTape = nil
	reverse(ctx, []types.Value{types.NewStr("abc")})
	if ctx.memo.next != 1 {
		t.Fatal("missing ordinary value")
	}
	ctx.Rebind(task.NewContext(), nil)
	if ctx.memo != nil {
		t.Fatal("new task inherited memo")
	}
}

func TestBuiltinMemoMissBackoff(t *testing.T) {
	ctx := newTestExecution()
	sin, _ := ctx.Registry.Get("sin")
	cos, _ := ctx.Registry.Get("cos")
	for i := range 64 {
		sin(ctx, []types.Value{types.NewFloat(float64(i))})
	}
	cos(ctx, []types.Value{types.NewFloat(0)})
	next := ctx.memo.next
	for i := range 64 {
		sin(ctx, []types.Value{types.NewFloat(float64(64 + i))})
		cos(ctx, []types.Value{types.NewFloat(0)})
		if ctx.memo.next != next {
			t.Fatal("unique stream displaced another builtin")
		}
	}
	for range 256 {
		sin(ctx, []types.Value{types.NewFloat(0.5)})
	}
	if ctx.memo.next != next+1 {
		t.Fatal("did not resume caching after the inputs started repeating")
	}
}
