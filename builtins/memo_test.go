package builtins

import (
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/config"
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

func TestBuiltinMemoNativeCollections(t *testing.T) {
	ctx := newTestExecution()
	size, _ := ctx.Registry.GetID("value_bytes")
	reverse, _ := ctx.Registry.GetID("reverse")
	list := types.NewList([]types.Value{types.NewInt(1), types.NewInt(2)})
	try := func(id int, v types.Value) (types.Value, bool) {
		return ctx.Session.TryUnaryWithExecution(id, ctx.Context, v, ctx)
	}
	if got, ok := try(size, list); !ok || got.Int() != int64(types.ValueBytes(list)) || ctx.memo != nil {
		t.Fatal("plain list size should need no result cache")
	}
	for _, v := range []types.Value{types.NewWaif(1, 2), types.NewAnon(3)} {
		if _, ok := try(size, types.NewList([]types.Value{v})); ok {
			t.Fatal("sizing must defer to the transaction")
		}
	}
	got, ok := try(reverse, list)
	if !ok || got.Get(1).Int() != 2 || got.Get(2).Int() != 1 {
		t.Fatal("native reverse")
	}
	r, ok := ctx.Session.CallByNameWithExecution("reverse", ctx, []types.Value{list})
	if !ok || !r.Val.SharesStorage(got) {
		t.Fatal("ordinary call did not reuse native result")
	}
	if _, ok := try(reverse, types.NewInt(3)); ok {
		t.Fatal("invalid argument must return to dispatch")
	}
	if got, ok := try(reverse, types.NewStr("aé")); !ok || got.Str() != "éa" {
		t.Fatal("native string reversal")
	}
}

func TestBuiltinMemoUnchangedStorage(t *testing.T) {
	ctx := newTestExecution()
	reverse, _ := ctx.Registry.Get("reverse")
	for _, v := range []types.Value{types.NewStr("x"), types.NewList([]types.Value{types.NewInt(7)})} {
		if r := reverse(ctx, []types.Value{v}); r.Val != v || ctx.memo.next != 0 {
			t.Fatal("retained an unchanged input")
		}
	}
	if r := reverse(ctx, []types.Value{types.NewStr("xyz")}); r.Val.Str() != "zyx" || ctx.memo.next != 1 {
		t.Fatal("lost reuse when the implementation produces a new value")
	}
}

func TestBuiltinMemoSelfComparison(t *testing.T) {
	ctx := newTestExecution()
	id, _ := ctx.Registry.GetID("equal")
	call, ok := ctx.Session.AdmitRepeatable(id, 2, ctx)
	if !ok || call.site == nil {
		t.Fatal("expected admission for deep comparisons")
	}
	list := types.NewList([]types.Value{types.NewInt(1)})
	nan := types.NewList([]types.Value{types.NewFloat(math.NaN())})
	for range 16 {
		for _, v := range []types.Value{list, nan} {
			got, ok := call.Call(ctx, []types.Value{v, v})
			if !ok || (got.Int() == 1) != (v == list) {
				t.Fatal("self-comparison must still check nested NaN")
			}
		}
	}
	if !list.StrictSelfEqualProven() || ctx.memo.next != 0 || call.site != nil {
		t.Fatal("list self-comparison should use its own proof and bypass the result memo")
	}
	ctx.SetBuiltinSite(nil, 5)
	other := types.NewList([]types.Value{types.NewInt(1)})
	for range 2 {
		result, ok := ctx.Session.CallByNameWithExecution("equal", ctx, []types.Value{list, other})
		if !ok || result.Val.Int() != 1 {
			t.Fatal("separate lists")
		}
	}
	if ctx.memo.next != 1 {
		t.Fatal("lost reuse for distinct list storage")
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

func TestBuiltinMemoDirectBatch(t *testing.T) {
	ctx := newTestExecution()
	p := new(bytecode.Program)
	for _, name := range []string{"sin", "reverse"} {
		id, _ := ctx.Registry.GetID(name)
		admit := func(prog *bytecode.Program, pc int) RepeatableCall {
			t.Helper()
			ctx.SetBuiltinSite(prog, pc)
			call, ok := ctx.Session.AdmitRepeatable(id, 1, ctx)
			if !ok {
				t.Fatal(name, "admission")
			}
			return call
		}
		cold := admit(p, 3)
		for i := range 64 {
			arg := types.NewFloat(float64(i))
			if name == "reverse" {
				arg = types.NewList([]types.Value{types.NewInt(int64(i))})
			}
			if _, ok := cold.Call(ctx, []types.Value{arg}); !ok {
				t.Fatal(name, i)
			}
		}
		if cold.site != nil || (name == "sin" && cold.DirectUnary() == nil) {
			t.Fatal(name, "still probing after repeated misses")
		}
		if admit(p, 3).site != nil {
			t.Fatal(name, "next batch did not use direct implementation")
		}
		if admit(p, 19).site == nil || admit(new(bytecode.Program), 3).site == nil {
			t.Fatal(name, "backoff leaked across programs or offsets")
		}
		for range 256 {
			cold = admit(p, 3)
		}
		if cold.site == nil {
			t.Fatal(name, "did not reconsider at a batch boundary")
		}
	}
}

func TestBuiltinMemoPolicyEviction(t *testing.T) {
	ctx := newTestExecution()
	p := new(bytecode.Program)
	id, _ := ctx.Registry.GetID("sin")
	admit := func(pc int) RepeatableCall {
		ctx.SetBuiltinSite(p, pc)
		call, ok := ctx.Session.AdmitRepeatable(id, 1, ctx)
		if !ok || call.site == nil {
			t.Fatalf("no site for pc %d", pc)
		}
		return call
	}
	first := admit(1)
	for i := 2; i <= len(ctx.memo.sites); i++ {
		admit(i)
	}
	last := admit(1 + len(ctx.memo.sites))
	first.Call(ctx, []types.Value{types.NewFloat(1)})
	if last.site.debt != 0 || first.site.pc != 1 {
		t.Fatalf("earlier site now pc %d, later site charged %d misses", first.site.pc, last.site.debt)
	}
}

// Compare the same native functions and dispatch paths with only result
// caching changed. Admission and transitions are part of the measurement.
func BenchmarkBuiltinMemo(b *testing.B) {
	for _, name := range []string{"sin", "listappend", "match"} {
		for _, input := range []string{"unique", "cycle"} {
			for _, mode := range []string{"direct", "adaptive"} {
				b.Run(name+"/"+input+"/cache="+mode, func(b *testing.B) {
					ds := Descriptors()
					for i := range ds {
						if ds[i].Name == name && mode == "direct" {
							ds[i] = ds[i].uncached()
						}
					}
					r, err := NewRegistryFromDescriptors(config.DefaultCapabilities(), ds)
					if err != nil {
						b.Fatal(err)
					}
					ctx := newTestExecutionForSession(NewSession(r, NoHost()))
					id, _ := r.GetID(name)
					list := types.NewList(make([]types.Value, 100))
					pattern := types.NewStr("[0-9]+")
					n := 1024
					if input == "cycle" {
						n = 4
					}
					inputs := make([][]types.Value, n)
					for i := range inputs {
						switch name {
						case "sin":
							inputs[i] = []types.Value{types.NewFloat(float64(i))}
						case "listappend":
							inputs[i] = []types.Value{list, types.NewInt(int64(i))}
						case "match":
							inputs[i] = []types.Value{types.NewStr(strconv.Itoa(i) + " apples"), pattern}
						}
					}
					i := 0
					if name == "sin" {
						var call RepeatableCall
						for b.Loop() {
							if i%64 == 0 {
								call, _ = ctx.Session.AdmitRepeatable(id, 1, ctx)
							}
							args := inputs[i%len(inputs)]
							if unary := call.DirectUnary(); unary != nil {
								unary(args[0])
							} else {
								call.Call(ctx, args)
							}
							i++
						}
						return
					}
					for b.Loop() {
						args := inputs[i%len(inputs)]
						fn := ctx.Session.ReadyBuiltin(id, ctx, args)
						fn(ctx, args)
						i++
					}
				})
			}
		}
	}
}
