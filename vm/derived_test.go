package vm

import (
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/coverage"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestDerivedPropertySnapshot(t *testing.T) {
	r := BuildVMRegistry()
	store := propertyReadTestStore(t)
	store.MarkHotProperty(0, "foo")
	vm := NewVM(store, newTestSession(r))
	vm.Context = task.NewContext()
	vm.Context.IsWizard = true
	vm.Resumable = true
	old := store.BeginSnapshot(0)
	vm.Context.StoreTxn = old
	defer func() { vm.Context.StoreTxn.Release() }()
	if ec := store.DirectTxn().SetPropertyValue(0, "foo", types.NewInt(11)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	p, diags := r.Compiler().CompileMOO([]string{"s=0; for i in [1..1800] s=s+#0.foo; endfor return s;"})
	if len(diags) != 0 {
		t.Fatal(diags)
	}
	vm.TickLimit = 100000
	requireInt(t, vm.Run(p), 1800*11)
	if renewed, _, _ := store.HotReadStats(); renewed != 1 || vm.Context.StoreTxn == old {
		t.Fatalf("expected first lookup to renew once, got %d", renewed)
	}
}

func TestDerivedPropertyCheckpoint(t *testing.T) {
	r := BuildVMRegistry()
	store := propertyReadTestStore(t)
	vm := NewVM(store, newTestSession(r))
	vm.Context = task.NewContext()
	vm.Context.IsWizard = true
	vm.Context.StoreTxn = store.BeginSnapshot(0)
	defer vm.Context.StoreTxn.Release()
	p, diags := r.Compiler().CompileMOO([]string{"s=0; for i in [1..1800] s=s+#0.secret; endfor return s;"})
	if len(diags) != 0 {
		t.Fatal(diags)
	}
	vm.TickLimit = 100000
	vm.Preempt = func(active *VM) {
		active.Context.IsWizard = false
		active.Context.Programmer = 1
	}
	requireError(t, vm.Run(p), types.E_PERM)
}

// Recording runs every canonical instruction. Compare live frame positions,
// values and budget consumption at preemptions as well as the final result.
func TestDerivedMatchesCanonical(t *testing.T) {
	r := BuildVMRegistry()
	for _, tc := range []struct {
		name, source string
		quota        bool
	}{
		{"integer expressions", "x = 1; for i in [1..1500] y = x; x = (x * 3 + i) % 101; endfor return {x,y,i};", false},
		{"negative modulo", "x = 1; n = -101; for i in [1..1500] x = (x * 3 + i) % n; endfor return x;", false},
		{"self add", "x=0; for i in [1..1500] x=x+i*3; endfor return x;", false},
		{"zero divisor", "x=0; for i in [1..1500] x = (i-2)/(i-555); endfor return x;", false},
		{"append alias", "x = {7}; a=x; for i in [1..1500] x={@x,i}; endfor return {a,x};", false},
		{"set alias", "x = {0,0,0,0}; a=x; for i in [1..1500] x[1+i%4]=i; endfor return {a,x};", false},
		{"set error", "x = {0,0,0,0}; for i in [1..15] x[i]=i; endfor return x;", false},
		{"map alias", "x = [1 -> 2]; a=x; for i in [1..1500] x[i%71]=i; endfor return {a,x};", false},
		{"UTF8", `s = "é"; a=s; for i in [1..1500] s=s+"中"; endfor return {a,s};`, false},
		{"escaping prefix", `s=""; for i in [1..80] a=s; s=s+"x"; endfor return {a,s};`, false},
		{"text columns", `s={}; for x,k in ("a界😀") s={@s,{x,k}}; endfor return s;`, false},
		{"text iteration", `s={}; for x in ("a界😀") s={@s,x}; endfor return s;`, false},
		{"duplicate columns", `s={}; for x,x in ({4,8}) s={@s,x}; endfor return s;`, false},
		{"mixed sites", "x=0; for i in [1..1500] x=x+#1.foo+#0.foo; endfor return x;", false},
		{"local receiver", "o=#1; s=0; for i in [1..1800] s=s+o.foo; endfor return s;", false},
		{"keyed constant", `o=#0; s=0; for i in [1..1800] s=s+o.m["k"]; endfor return s;`, false},
		{"keyed missing", "o=#0; for i in [1..1800] v=`o.m[\"absent\"] ! E_RANGE => 21'; endfor return v;", false},
		{"private override", "x=0; for i in [1..70] x=x+#1.foo; if(i==25) #1.foo=17; endif endfor return x;", false},
		{"map observation", `x=0; for i in [1..80] x=x+#0.m["k"]; if(i==25) #0.m["k"]=13; endif endfor return x;`, false},
		{"logic and floats", "x=1.0; for i in [1..400] x = (x * 2.0 - 0.5) / 2.0; y = i > 10 && x || 0; endfor return y;", false},
		{"list quota", "x={}; for i in [1..100] x={@x,i}; endfor return x;", true},
		{"map quota", "x=[]; for i in [1..100] x[i]=i; endfor return x;", true},
		{"string quota", `x=""; for i in [1..100] x=x+"a"; endfor return x;`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, diags := r.Compiler().CompileMOO([]string{tc.source})
			if len(diags) > 0 {
				t.Fatal(diags)
			}
			type checkpoint struct {
				ip, sp int
				ticks  int64
				locals string
			}
			run := func(canonical bool, limit int64) (types.Result, int64, []checkpoint) {
				store := propertyReadTestStore(t)
				m := NewVM(store, newTestSession(r))
				m.Context = task.NewContext()
				m.Context.IsWizard = true
				m.Context.StoreTxn = store.BeginSnapshot(0)
				defer m.Context.StoreTxn.Release()
				if canonical {
					m.Context.Coverage = new(coverage.Recording)
				}
				if tc.quota {
					m.Context.PendingEffects = []task.PendingEffect{{Kind: task.PendingEffectServerOptions, ServerOptions: &task.PendingServerOptions{
						MaxListValueBytes: 128, MaxMapValueBytes: 512, MaxStringConcat: 12, MaxConcatCatchable: true,
					}}}
				}
				var checkpoints []checkpoint
				m.Preempt = func(vm *VM) {
					f := vm.CurrentFrame()
					checkpoints = append(checkpoints, checkpoint{f.IP, vm.SP, vm.Ticks, types.NewList(f.Locals).String()})
				}
				m.TickLimit = limit
				result := m.Run(p)
				return result, m.Ticks, checkpoints
			}
			for _, limit := range []int64{13, 1024, 1031, 100000} {
				want, ticks, points := run(true, limit)
				got, used, gotPoints := run(false, limit)
				if got.Flow != want.Flow || got.Error != want.Error || got.Reason != want.Reason ||
					got.Val.String() != want.Val.String() || ticks != used || !slices.Equal(points, gotPoints) {
					t.Fatalf("budget %d: optimized %v %v %v ticks %d checkpoints %d, canonical %v %v %v ticks %d checkpoints %d",
						limit, got.Flow, got.Error, got.Val, used, len(gotPoints), want.Flow, want.Error, want.Val, ticks, len(points))
				}
				if tc.quota && limit == 100000 {
					requireError(t, got, types.E_QUOTA)
				} else if limit == 100000 && tc.name != "zero divisor" && tc.name != "set error" && got.Flow != types.FlowReturn {
					t.Fatalf("expected successful execution, got %v", got.Error)
				}
			}
		})
	}
}

func BenchmarkDerived(b *testing.B) {
	for _, tc := range []struct{ name, source string }{
		{"arithmetic", "x = 1; for i in [1..10000] x = (x * 3 + i) % 101; endfor return x;"},
		{"list", "x = {}; for i in [1..10000] x = {@x, i}; endfor return x;"},
		{"set", "x = {0,0,0,0}; for i in [1..10000] x[1 + i % 4] = i; endfor return x;"},
		{"map", "x = []; for i in [1..10000] x[i % 1000] = i; endfor return x;"},
		{"string", `x = ""; for i in [1..10000] x = x + "a"; endfor return x;`},
		{"property", "x = 0; for i in [1..10000] x = x + #1.foo; endfor return x;"},
		{"name", "for i in [1..10000] x = #1.NaMe; endfor return x;"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			p, r := compileBench(b, tc.source)
			store := propertyReadTestStore(b)
			session := newTestSession(r)
			b.ReportAllocs()
			for b.Loop() {
				vm := NewVM(store, session)
				vm.Context = task.NewContext()
				vm.Context.StoreTxn = store.BeginSnapshot(0)
				vm.TickLimit = 1000000
				result := vm.Run(p)
				vm.Context.StoreTxn.Release()
				if result.Flow == types.FlowException {
					b.Fatal(result.Error)
				}
			}
		})
	}
}

func TestDerivedAllocationBound(t *testing.T) {
	r := BuildVMRegistry()
	s := newTestSession(r)
	p, diagnostics := r.Compiler().CompileMOO([]string{"x = {}; for i in [1..10000] x = {@x, i}; endfor return x;"})
	if len(diagnostics) != 0 {
		t.Fatal(diagnostics)
	}
	allocs := testing.AllocsPerRun(3, func() {
		vm := NewVM(nil, s)
		vm.TickLimit = 1000000
		if got := vm.Run(p); got.Val.Type() != types.TYPE_LIST || got.Val.Len() != 10000 || got.Val.Get(10000).Int() != 10000 {
			t.Fatal(got)
		}
	})
	if allocs >= 1000 {
		t.Fatalf("10,000 appends allocated %.0f times", allocs)
	}
}
