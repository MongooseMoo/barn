package vm

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/coverage"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestPropertyAssignmentsStayInInterpreter(t *testing.T) {
	for _, tc := range []struct{ setup, body string }{
		{"", "x=#0.foo;"},
		{"", "#0.foo=i;"},
		{"s=#1.name;", "#1.name=s;"},
		{"o=#0; o.foo={1,2};", "o.foo[2]=i;"},
		{"o=#0; o.foo={1,{2,3}};", "o.foo[2][1]=i;"},
	} {
		t.Run(tc.body, func(t *testing.T) {
			m, compile := newParityVM(t)
			m.Store = propertyReadTestStore(t)
			makeTestWizard(m.Context, m.Store)
			m.Context.StoreTxn = m.Store.BeginSnapshot(0)
			defer m.Context.StoreTxn.Release()
			m.beginProgram(compile(tc.setup + " for i in [1..30] " + tc.body + " endfor return i;"))
			f := m.CurrentFrame()
			for bytecode.OpCode(f.Program.Code[f.IP]) != bytecode.OP_LOOP_WIDE {
				if err := m.Step(); err != nil {
					t.Fatal(err)
				}
			}
			if err := m.Step(); err != nil {
				t.Fatal(err)
			}
			var loop registerLoop
			loop.run(m, f, f.IP)
			if f.Locals[loop.next].Int() != 2 {
				t.Fatal("range optimizer skipped property accesses")
			}
		})
	}
}

func TestPropertyRangeRestoresOriginal(t *testing.T) {
	for _, tc := range []struct {
		setup, body string
		initial     types.Value
	}{
		{"", "#0.foo=i;", types.NewInt(42)},
		{"#0.foo={0};", "#0.foo[1]=i;", types.NewList([]types.Value{types.NewInt(42)})},
	} {
		t.Run(tc.body, func(t *testing.T) {
			m, compile := newParityVM(t)
			m.Store = propertyReadTestStore(t)
			makeTestWizard(m.Context, m.Store)
			if ec := m.Store.DirectTxn().SetPropertyValue(0, "foo", tc.initial); ec != types.E_NONE {
				t.Fatal(ec)
			}
			tx := m.Store.BeginSnapshot(0)
			defer tx.Release()
			m.Context.StoreTxn = tx
			requireInt(t, m.Run(compile(tc.setup+" for i in [1..100] "+tc.body+" endfor return i;")), 100)
			other := m.Store.BeginSnapshot(0)
			defer other.Release()
			if ec := other.SetPropertyValue(0, "foo", types.NewInt(77)); ec != types.E_NONE {
				t.Fatal(ec)
			}
			if ec := other.Commit(); ec != types.E_NONE {
				t.Fatal(ec)
			}
			if ec := tx.Commit(); ec != types.E_INVARG || !tx.ValidationFailed() {
				t.Fatalf("restoring the original at i=42 must retain its read, commit = %v", ec)
			}
		})
	}
}

func TestDerivedPropertySnapshot(t *testing.T) {
	r := BuildVMRegistry()
	store := propertyReadTestStore(t)
	store.MarkHotProperty(0, "foo")
	vm := NewVM(store, newTestSession(r))
	vm.Context = task.NewContext()
	makeTestWizard(vm.Context, store)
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
	makeTestWizard(vm.Context, store)
	vm.Context.StoreTxn = store.BeginSnapshot(0)
	defer vm.Context.StoreTxn.Release()
	p, diags := r.Compiler().CompileMOO([]string{"s=0; for i in [1..1800] s=s+#0.secret; endfor return s;"})
	if len(diags) != 0 {
		t.Fatal(diags)
	}
	vm.TickLimit = 100000
	vm.Preempt = func(active *VM) {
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
		{"while less", "i = -10; while (i < 1500) i = i + 1; endwhile return i;", false},
		{"while mixed", "i = 0; while (i < 1500.0) i = i + 1; endwhile return i;", false},
		{"while float", "i = 0.0; while (i < 1500.0) i = i + 1.0; endwhile return i;", false},
		{"while comparison stored", "i=0; while (ok = i < 1500) i=i+1; endwhile return {ok,i};", false},
		{"alternating local read", "s=0; i=0; while(i<1500) if(i%2) o=#0; else o=#1; endif s=s+length(o.name); i=i+1; endwhile return s;", false},
		{"range crosses zero", "x=7; for i in [-1000..1500] x=x+i; endfor return {x,i};", false},
		{"range constant overflow", "x=7; k=9223372036854775807; for i in [1..1025] x=x+k; endfor return {x,i,k};", false},
		{"repeated scalar site", "for k in ({1, 0.5, 2}) x=k; for i in [1..1500] x=x+k; endfor endfor return {x,i,k};", false},
		{"nested scalar sites", "x=0; for i in [1..4] for j in [1..1200] x=x+j; endfor endfor return {x,i,j};", false},
		{"cursor on left", "x=1; for i in [-1000..1100] x=i+x; endfor return {x,i};", false},
		{"integer with float addend", "x=0; try for i in [1..1500] x=x+0.5; endfor except e (ANY) return {e[1],i,x}; endtry return x;", false},
		{"integer expressions", "x = 1; for i in [1..1500] y = x; x = (x * 3 + i) % 101; endfor return {x,y,i};", false},
		{"branch register pressure", "c=0; for i in [1..100] if(i%2) c=" + strings.Repeat("i+(", 17) + "i" + strings.Repeat(")", 17) + "; endif c=c" + strings.Repeat("+1", 14) + "; endfor return c;", false},
		{"branch count", "c=0; for i in [1..1500] if(i%2==0) c=c+1; endif endfor return c;", false},
		{"branch maximum", "m=0; for i in [1..1500] x=i%1000; if(x>m) m=x; endif endfor return {m,x};", false},
		{"branch updates", "a=1; b=2; for i in [1..1500] if(i%2) a=b; b=i; else b=a+1; endif x=a+b; endfor return {x,a,b};", false},
		{"branch short circuit", "c=0; for i in [1..1500] if(i==5 || (i!=7 && 20/(i-5))) c=c+1; endif endfor return c;", false},
		{"branch ternary", "c=0; for i in [1..1500] c=c+(i%3 ? 1 | 2); endfor return c;", false},
		{"branch skipped store", "c=0; for i in [1..1500] if(!c) c=1; else if(i>1500) a=i; endif endif endfor return c;", false},
		{"branch partial failure", "c=0; try for i in [1..1500] c=c+1; if(i>2) x=5/(i-50); endif endfor except e (E_DIV) return {c,x,i,e[1]}; endtry return 0;", false},
		{"bitwise", "a=-6; for i in [1..1500] x=a &. i; y=a |. i; z=a ^. i; endfor return {x,y,z,i};", false},
		{"shift power complement", "for i in [1..1500] x=~i; y=x >> (i%65); z=i << (i%65); a=i^3; endfor return {x,y,z,a};", false},
		{"shift overflow", "try for i in [1..70] x=i >> i; endfor except e (ANY) return {i,x,e[1..3]}; endtry return 0;", false},
		{"shift negative", "try for i in [1..70] x=i << (5-i); endfor except e (E_INVARG) return {i,x,e[1..3]}; endtry return 0;", false},
		{"negative exponent", "for i in [1..8] x=i ^ (5-i); endfor return x;", false},
		{"complement type", "a=1; b=2; try for i in [1..10] x=~a; a=b; b=1.0; endfor except e (E_TYPE) return {i,x,e[1..3]}; endtry return 0;", false},
		{"bitwise type change", "a=1; b=2; try for i in [1..100] x=a &. i; a=b; b=1.0; endfor except (E_TYPE) return {x,i}; endtry return 0;", false},
		{"comparisons", `a=#5; b=1.5; c=E_TYPE; d="ABC"; e={1,"A"}; f={1,"a"};
			for i in [1..1500]
				x=a==#6; y=b!=1.5; z=c==E_TYPE; u=d<"z"; v=e==f;
			endfor return {x,y,z,u,v,i};`, false},
		{"type change", "a=1; b=2; for i in [1..1500] x=a+a; a=b; b=1.0; endfor return x;", false},
		{"invalid comparison", "a=1; b=2; for i in [1..1500] x=a<1; a=b; b=#5; endfor return x;", false},
		{"negative modulo", "x = 1; n = -101; for i in [1..1500] x = (x * 3 + i) % n; endfor return x;", false},
		{"self add", "x=0; for i in [1..1500] x=x+i*3; endfor return x;", false},
		{"zero divisor", "x=0; for i in [1..1500] x = (i-2)/(i-555); endfor return x;", false},
		{"append alias", "x = {7}; a=x; for i in [1..1500] x={@x,i}; endfor return {a,x};", false},
		{"nested list alias", "l={1,{2,3}}; a=l; for i in [1..1800] l[2][1]=i; endfor return {l,a};", false},
		{"nested changing index", "l={{1},{2}}; for i in [1..1800] k=i%2+1; v=l[k][1]=i; endfor return {l,v};", false},
		{"nested five", "l={{{{{1}}}}}; for i in [1..1800] l[1][1][1][1][1]=i; endfor return l;", false},
		{"nested mixed map", "l={[\"b\" -> 1]}; a=l; for i in [1..1800] l[1][\"b\"]=i; endfor return {l,a};", false},
		{"nested map", "l=[\"a\" -> [\"b\" -> 1]]; a=l; for i in [1..1800] l[\"a\"][\"b\"]=i; endfor return {l,a};", false},
		{"nested range", "l={{1,2,3}}; a=l; for i in [1..1800] l[1][2..3]={i,i}; endfor return {l,a};", false},
		{"nested full replacement", "l={{1,2}}; a=l; for i in [1..80] l[1][1..2]={i,i}; endfor return {l,a};", false},
		{"nested parent quota", "l={{1}}; v=1; for i in [1..12] l[1][1]=v; v={v,v}; endfor return l;", true},
		{"nested immediate read", "l={{1}}; s=0; for i in [1..1500] a=l; l[1][1]=i; s=s+a[1][1]+l[1][1]; endfor return {l,s};", false},
		{"nested bad key", "l={{1}}; try for i in [1..5] l[1][i]=i; endfor except e (ANY) return {l,i,e[1]}; endtry return 0;", false},
		{"set alias", "x = {0,0,0,0}; a=x; for i in [1..1500] x[1+i%4]=i; endfor return {a,x};", false},
		{"set error", "x = {0,0,0,0}; for i in [1..15] x[i]=i; endfor return x;", false},
		{"map alias", "x = [1 -> 2]; a=x; for i in [1..1500] x[i%71]=i; endfor return {a,x};", false},
		{"UTF8", `s = "é"; a=s; for i in [1..1500] s=s+"中"; endfor return {a,s};`, false},
		{"prepend", `s="é"; a=s; for i in [1..1500] s="中"+s; endfor return {a,s,i};`, false},
		{"changing prefix", `s="!"; x="a"; y="bc"; for i in [1..1500] tmp=x; x=y; y=tmp; s=x+s; endfor return {s,i};`, false},
		{"changing suffix", `s="!"; x="a"; y="bc"; for i in [1..1500] tmp=x; x=y; y=tmp; s=s+x; endfor return {s,i};`, false},
		{"empty prefix", `s="!"; x=""; for i in [1..1500] s=x+s; endfor return {s,i};`, false},
		{"prefix type change", `s="!"; x="a"; y="b"; z=1; try for i in [1..100] x=y; y=z; s=x+s; endfor except (E_TYPE) return {s,i}; endtry return 0;`, false},
		{"escaping suffix", `s=""; for i in [1..80] a=s; s="x"+s; endfor return {a,s};`, false},
		{"prepend quota", `x=""; for i in [1..100] x="ab"+x; endfor return x;`, true},
		{"right self add", "x=1; for i in [1..1500] x=i+x; endfor return x;", false},
		{"escaping prefix", `s=""; for i in [1..80] a=s; s=s+"x"; endfor return {a,s};`, false},
		{"text columns", `s={}; for x,k in ("a界😀") s={@s,{x,k}}; endfor return s;`, false},
		{"text iteration", `s={}; for x in ("a界😀") s={@s,x}; endfor return s;`, false},
		{"duplicate columns", `s={}; for x,x in ({4,8}) s={@s,x}; endfor return s;`, false},
		{"mixed sites", "x=0; for i in [1..1500] x=x+#1.foo+#0.foo; endfor return x;", false},
		{"local receiver", "o=#1; s=0; for i in [1..1800] s=s+o.foo; endfor return s;", false},
		{"property read", "for i in [1..1800] x=#0.foo; endfor return {i,x};", false},
		{"property write", "for i in [1..1800] #0.foo=i; endfor return {i,#0.foo};", false},
		{"property same", "s=#0.foo; for i in [1..1800] #0.foo=s; endfor return {i,#0.foo};", false},
		{"property name", "s=#1.name; for i in [1..1800] #1.name=s; endfor return {i,#1.name};", false},
		{"property list", "o=#0; a=o.foo={1,2}; for i in [1..1800] o.foo[2]=i; endfor return {i,o.foo,a};", false},
		{"property nested", "o=#0; a=o.foo={1,{2,3}}; for i in [1..1800] o.foo[2][1]=i; endfor return {i,o.foo,a};", false},
		{"property varying index", "#0.foo={0,0,0,0}; for i in [1..4] #0.foo[i]=i; endfor return #0.foo;", false},
		{"property alias", "o=#0; #0.foo=#1; for i in [1..3] o=o.foo; endfor return o;", false},
		{"property map", "for i in [1..1800] #0.m[1]=i; endfor return #0.m;", false},
		{"property changing source", "x=0; for i in [1..1800] #0.foo=x; x=i; endfor return #0.foo;", false},
		{"observed writes", "s=0; for i in [1..1800] #0.foo=i; s=s+#0.foo; endfor return s;", false},
		{"alternating receivers", "s=0; for i in [1..1200] o=i%2 ? #1 | #0; o.foo=i; s=s+o.foo; endfor return {s,#1.foo,#0.foo};", false},
		{"changing names", `s=""; for i in [1..120] n=i%2 ? "east" | "west"; #1.name=n; s=s+#1.name; endfor return s;`, false},
		{"dynamic writes", `s=0; for i in [1..1200] n=i%2 ? "foo" | "secret"; #0.(n)=i; s=s+#0.(n); endfor return s;`, false},
		{"dynamic builtin", `o=#1; for i in [1..500] n=i%2 ? "name" | "foo"; o.(n)="here"; endfor return {o.name,o.foo};`, false},
		{"dynamic expression", `o=#0; n="foo"; for i in [1..500] o.(n)=i+o.(n); endfor return o.foo;`, false},
		{"staged list bounds", "o=#0; o.foo={1,2}; s=0; for i in [1..600] j=i%3; o.foo[1]=i; s=s+`o.foo[j] ! E_RANGE => 0'; endfor return s;", false},
		{"nested results and aliases", "o=#0; o.foo={{1,2},{3,4}}; s=0; i=0; while (i<1200) i=i+1; j=1+i%2; before=o.foo; v=(o.foo[j][j]=i); s=s+before[j][j]+o.foo[j][j]+v; endwhile return {s,before,o.foo};", false},
		{"deep edit", "o=#0; o.foo={{{0,1,2}}}; for i in [1..700] o.foo[1][1][3]=i; endfor return o.foo;", false},
		{"list edit quota", "o=#0; o.foo={0}; v=1; for i in [1..12] o.foo[1]=v; v={v,v}; endfor return o.foo;", true},
		{"single slot readback", "l={}; for x in [1..128] l={@l,x}; endfor old=l; for i in [1..200] v=l[1]=i; endfor return {old,l,v};", false},
		{"indexed batch failure", "l={1,2,3,4,5,6,7,8}; l[1]=99; old=l; try for i in [1..9] l[i]=i+1; endfor except e (E_RANGE) return {old,l,i,e[1]}; endtry return 0;", false},
		{"nested list property", "l={}; for x in [1..128] l={@l,x}; endfor o=#0; o.foo={l,l}; old=o.foo; for i in [1..200] o.foo[2][128]=i; endfor return {old,o.foo};", false},
		{"keyed constant", `o=#0; s=0; for i in [1..1800] s=s+o.m["k"]; endfor return s;`, false},
		{"keyed missing", "o=#0; for i in [1..1800] v=`o.m[\"absent\"] ! E_RANGE => 21'; endfor return v;", false},
		{"private override", "x=0; for i in [1..70] x=x+#1.foo; if(i==25) #1.foo=17; endif endfor return x;", false},
		{"map observation", `x=0; for i in [1..80] x=x+#0.m["k"]; if(i==25) #0.m["k"]=13; endif endfor return x;`, false},
		{"logic and floats", "x=1.0; for i in [1..400] x = (x * 2.0 - 0.5) / 2.0; y = i > 10 && x || 0; endfor return y;", false},
		{"builtin calls", "for i in [1..1500] x=task_id(); y=abs(-i); z=min(i,7,y); endfor return {x,y,z,i};", false},
		{"fixed builtin arguments", "a={3,4}; for i in [1..1500] x=listappend(a,5); y=reverse(a); z=sin(0.5); endfor return {a,x,y,z,i};", false},
		{"changing builtin arguments", "a=0; for i in [1..1500] x=abs(a); a=i; y=abs(a); z=abs(-i); endfor return {x,y,z,i};", false},
		{"fixed call before failure", "try for i in [1..100] x=sqrt(2.0); y=3/(i-20); endfor except e (E_DIV) return {x,y,i,e[1]}; endtry return 0;", false},
		{"nested builtin calls", "s=0; for i in [1..1500] s=s+length(tostr(i,abs(3-i))); endfor return {s,i};", false},
		{"builtin call appended", "x={}; for i in [1..1500] x={@x,toobj(i)}; endfor return x;", false},
		{"builtin list argument", "l={3,4}; for i in [1..600] x=listappend(l,i); y=is_member(i,x); endfor return {l,x,y};", false},
		{"accumulator as argument", `s=""; for i in [1..80] a=length(s); s=s+"x"; endfor return {a,s};`, false},
		{"builtin object reads", "for i in [1..600] x=valid(toobj(i)); y=parent(#1); z=max_object(); endfor return {x,y,z};", false},
		{"builtin domain error", "try for i in [1..100] x=sqrt(50.0-tofloat(i)); endfor except e (ANY) return {x,i,e[1..3]}; endtry return 0;", false},
		{"builtin type error", "a=1; b=2; try for i in [1..100] x=abs(a); a=b; b={}; endfor except e (ANY) return {x,i,e[1..3]}; endtry return 0;", false},
		{"builtin arity error", "try for i in [1..100] x=abs(i,i); endfor except e (ANY) return {i,e[1..3]}; endtry return 0;", false},
		{"builtin argument quota", "x=0; for i in [1..100] x=strcmp(\"" + strings.Repeat("a", builtins.MinListValueBytesLimit) + "\",\"b\"); endfor return x;", true},
		{"negation", "a=1; b=2; for i in [1..1500] x=-a; a=b; b=1.5; endfor return x;", false},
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
				ip, sp        int
				ticks         int64
				locals, stack string
			}
			run := func(canonical bool, limit int64) (types.Result, int64, []checkpoint) {
				store := propertyReadTestStore(t)
				m := NewVM(store, newTestSession(r))
				m.Context = task.NewContext()
				makeTestWizard(m.Context, store)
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
					checkpoints = append(checkpoints, checkpoint{f.IP, vm.SP, vm.Ticks, types.NewList(f.Locals).String(), types.NewList(vm.Stack[:vm.SP]).String()})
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
				} else if (tc.name == "invalid comparison" || tc.name == "while mixed") && limit == 100000 {
					requireError(t, got, types.E_TYPE)
				} else if limit == 100000 && tc.name != "zero divisor" && tc.name != "set error" && got.Flow != types.FlowReturn {
					t.Fatalf("expected successful execution, got %v", got.Error)
				}
			}
		})
	}
}

var countedComparisons = []struct{ name, source string }{
	{"object", "a = #5; x = 0; for i in [1..1000000] x = a == #6; endfor return x;"},
	{"float", "a = 1.5; x = 0; for i in [1..1000000] x = a == 2.5; endfor return x;"},
	{"error", "a = E_TYPE; x = 0; for i in [1..1000000] x = a == E_PERM; endfor return x;"},
	{"string", `a = "A"; x = 0; for i in [1..1000000] x = a == "a"; endfor return x;`},
	{"order", `a = "a"; x = 0; for i in [1..1000000] x = a < "B"; endfor return x;`},
	{"list", "a = {1}; b = {2}; x = 0; for i in [1..1000000] x = a == b; endfor return x;"},
	{"integer", "a = 5; x = 0; for i in [1..1000000] x = a == 6; endfor return x;"},
}

func startRegisterLoop(t *testing.T, source string) (*VM, *StackFrame) {
	t.Helper()
	m, compile := newParityVM(t)
	m.beginProgram(compile(source))
	f := m.CurrentFrame()
	for bytecode.OpCode(f.Program.Code[f.IP]) != bytecode.OP_FOR_RANGE_CHECK_WIDE {
		if err := m.Step(); err != nil {
			t.Fatal(err)
		}
	}
	return m, f
}

// A batch makes repeatable calls itself, and leaves every other builtin call
// to the interpreter.
func TestRegisterBuiltinCalls(t *testing.T) {
	for _, tc := range []struct {
		body    string
		batched bool
	}{
		{"x = sin(0.5);", true},
		{"x = max(i, 3, -i);", true},
		{"x = server_version();", true},
		{"x = set_task_local(i);", false},
		{"x = ticks_left();", false},
		{"x = all_members(i, {1, 2});", false},
		{"x = max(1, 2, 3, 4, i);", false}, // more arguments than a call holds
	} {
		t.Run(tc.body, func(t *testing.T) {
			m, f := startRegisterLoop(t, "for i in [1..6] "+tc.body+" endfor return x;")
			var loop registerLoop
			loop.run(m, f, f.IP)
			if got := loop.ticks != 0 && f.Locals[loop.next].IsInt() && f.Locals[loop.next].Int() == 7; got != tc.batched {
				t.Fatalf("batched = %v, want %v", got, tc.batched)
			}
		})
	}
}

func TestBuiltinReuseAcrossCallsAndBatches(t *testing.T) {
	m, f := startRegisterLoop(t, "for i in [1..12] x=abs(i%3); y=abs(1); z=task_id(); endfor return {x,y,z};")
	// Count actual invocations of the pure implementation. Replacing it
	// also disables the direct native unary shortcut.
	var calls, ambient int
	ds := Descriptors()
	for i := range ds {
		switch ds[i].Name {
		case "abs":
			fn := ds[i].Implementation
			ds[i].Implementation = func(ctx *builtins.Execution, args []types.Value) types.Result {
				calls++
				return fn(ctx, args)
			}
		case "task_id":
			// Repeatable ambient calls must still run every time.
			ds[i].Implementation = func(_ *builtins.Execution, _ []types.Value) types.Result {
				ambient++
				return types.Ok(types.NewInt(int64(ambient)))
			}
		}
	}
	r, err := builtins.NewRegistryFromDescriptors(config.DefaultCapabilities(), ds)
	if err != nil {
		t.Fatal(err)
	}
	m.Builtins = newTestSession(r)
	// Seed one value through ordinary dispatch outside the counted loop. A
	// site keeps results only after it repeats, so call until it does.
	const seeds = 100
	for range seeds {
		if result, ok := m.Builtins.CallByNameWithExecution("abs", m.builtinExecution(), []types.Value{types.NewInt(1)}); !ok || result.Val.Int() != 1 {
			t.Fatalf("ordinary call: %+v", result)
		}
	}
	seeded := calls
	if seeded == seeds {
		t.Fatal("no repeated ordinary call reused its result")
	}
	var loop registerLoop
	pc := f.IP
	if !loop.derive(m, f, pc) || loop.ticks == 0 {
		t.Fatal("expected a counted loop")
	}
	for batch := 1; batch <= 2; batch++ {
		m.TickLimit = m.Ticks + 6*loop.ticks + 1
		loop.run(m, f, pc)
		if next := f.Locals[loop.next].Int(); next != int64(6*batch+1) || calls-seeded != 2 {
			t.Fatalf("batch %d: cursor %d, calls %d, want one call per input not seeded", batch, next, calls-seeded)
		}
		if ambient != 6*batch {
			t.Fatalf("batch %d: replacement called %d times, want %d", batch, ambient, 6*batch)
		}
	}
}

func TestBuiltinMemoMixedSites(t *testing.T) {
	m, f := startRegisterLoop(t, "for i in [1..96] x=abs(i+100); y=abs(i%3); endfor return {x,y};")
	var unique, repeating int
	ds := Descriptors()
	for i := range ds {
		if ds[i].Name == "abs" {
			fn := ds[i].Implementation
			ds[i].Implementation = func(ctx *builtins.Execution, args []types.Value) types.Result {
				if args[0].Int() > 100 {
					unique++
				} else {
					repeating++
				}
				return fn(ctx, args)
			}
		}
	}
	r, err := builtins.NewRegistryFromDescriptors(config.DefaultCapabilities(), ds)
	if err != nil {
		t.Fatal(err)
	}
	m.Builtins = newTestSession(r)
	var loop registerLoop
	pc := f.IP
	if !loop.derive(m, f, pc) || loop.ticks == 0 {
		t.Fatal("expected counted calls")
	}
	for range 4 {
		m.TickLimit = m.Ticks + 24*loop.ticks + 1
		loop.run(m, f, pc)
	}
	if unique != 96 || repeating > 12 || repeating < 3 {
		t.Fatalf("unique calls %d, recurring calls %d", unique, repeating)
	}
}

// A protected builtin goes to its #0:bf_ wrapper from a loop as from anywhere.
func TestRegisterCallHonorsProtection(t *testing.T) {
	m, f := startRegisterLoop(t, "for i in [1..6] x = abs(i); endfor return x;")
	m.Context.ThisObj = 1
	m.Context.ServerOptions = &task.PendingServerOptions{ProtectedBuiltins: map[string]bool{"abs": true}}
	var loop registerLoop
	loop.run(m, f, f.IP)
	if got := f.Locals[loop.next].Int(); got != 1 {
		t.Fatalf("batch made a protected call: cursor %d", got)
	}
}

func TestRegisterPrepend(t *testing.T) {
	m, f := startRegisterLoop(t, `s="!"; x="a"; y="bc"; for i in [1..4] tmp=x; x=y; y=tmp; s=x+s; endfor return s;`)
	var loop registerLoop
	loop.run(m, f, f.IP)
	if loop.edit.kind != regStringPrepend || f.Locals[loop.next].Int() != 5 {
		t.Fatal("prepend did not batch")
	}
	if got := f.Locals[loop.edit.dst].Str(); got != "abcabc!" {
		t.Fatalf("prepended chunks in wrong order: %q", got)
	}
}

func TestRegisterBitwise(t *testing.T) {
	for _, tc := range []struct {
		op   string
		want int64
	}{
		{"&.", 2},
		{"|.", -2},
		{"^.", -4},
		{"<<", -384},
		{">>", 288230376151711743},
		{"^", 46656},
	} {
		t.Run(tc.op, func(t *testing.T) {
			m, f := startRegisterLoop(t, "a=-6; for i in [1..6] x=a "+tc.op+" i; endfor return x;")
			var loop registerLoop
			loop.run(m, f, f.IP)
			if loop.ticks == 0 || f.Locals[loop.next].Int() != 7 {
				t.Fatal("bitwise loop did not batch")
			}
			if got := f.Locals[loop.stores[0].slot]; !got.IsInt() || got.Int() != tc.want {
				t.Fatalf("got %v, want %d", got, tc.want)
			}
		})
	}
}

func TestRegisterComplement(t *testing.T) {
	m, f := startRegisterLoop(t, "for i in [1..6] x=~i; endfor return x;")
	var loop registerLoop
	loop.run(m, f, f.IP)
	if loop.ticks == 0 || f.Locals[loop.next].Int() != 7 || f.Locals[loop.stores[0].slot].Int() != -7 {
		t.Fatal("complement did not batch correctly")
	}
}

func TestScalarMembershipTypeAndPosition(t *testing.T) {
	m := NewVM(nil, nil)
	for _, value := range []types.Value{types.NewObj(2), types.NewErr(types.E_ARGS)} {
		list := types.NewList([]types.Value{types.NewInt(value.Int()), value, value})
		if m.listIndex(value, list) != 2 || m.listIndex(value, types.NewEmptyList()) != 0 {
			t.Fatalf("wrong first match for %v", value)
		}
	}
}

func BenchmarkIntegerOperators(b *testing.B) {
	for _, expr := range []string{"i >> 1", "i << 1", "~i", "i ^ 2"} {
		benchmarkRegisterLoop(b, expr, "c=0; for i in [1..300000] c=c+("+expr+"); endfor return c;")
	}
	for _, expr := range []string{"#100", "E_ARGS"} {
		benchmarkRegisterLoop(b, expr, "l={}; for i in [1..100] l={@l,toobj(i)}; endfor c=0; for i in [1..50000] c=c+("+expr+" in l); endfor return c;")
	}
}

func TestRegisterComparisons(t *testing.T) {
	for _, tc := range countedComparisons {
		t.Run(tc.name, func(t *testing.T) {
			m, f := startRegisterLoop(t, tc.source)
			var loop registerLoop
			m.Ticks = 1023
			loop.run(m, f, f.IP)
			if m.Ticks != 1023 || loop.ticks == 0 {
				t.Fatal("checkpoint must defer an eligible batch")
			}
			m.Ticks++
			loop.run(m, f, f.IP)
			if f.Locals[loop.next].Int() <= 2 {
				t.Fatal("comparison did not batch after checkpoint")
			}
		})
	}
}

func TestRegisterIndexedListBatch(t *testing.T) {
	for _, tc := range []struct {
		body  string
		batch bool
	}{{"l[2]=i", true}, {"v=l[2]=i", false}} {
		m, f := startRegisterLoop(t, "l={1,2,3,4,5,6,7,8}; l[1]=99; old=l; for i in [1..20] "+tc.body+"; endfor return {l,old};")
		var loop registerLoop
		loop.run(m, f, f.IP)
		if (loop.ticks != 0) != tc.batch {
			t.Fatalf("%s: unexpected batch admission, ticks %d", tc.body, loop.ticks)
		}
		if tc.batch {
			got := f.Locals[loop.edit.dst]
			if got.Get(1) != types.NewInt(99) || got.Get(2) != types.NewInt(20) {
				t.Fatalf("batch lost initial or final edit: %v", got)
			}
		}
	}
}

func TestRegisterTypeFailure(t *testing.T) {
	m, f := startRegisterLoop(t, "a=1.0; b=2.0; for i in [1..20] x=a+a; a=b; b=i; endfor return x;")
	var loop registerLoop
	ip := f.IP
	// The first back edge sees floats. The second sees integers and
	// would succeed if the VM retried the declined batch.
	for next := int64(2); next <= 21; next++ {
		for {
			if err := m.Step(); err != nil {
				t.Fatal(err)
			}
			if f.IP == ip {
				break
			}
		}
		loop.run(m, f, ip)
		if f.Locals[loop.next].Int() != next {
			t.Fatalf("unexpected batch at back edge %d", next-1)
		}
	}
	f.Locals[loop.next] = types.NewInt(1)
	loop.run(m, f, ip)
	if f.Locals[loop.next].Int() != 21 {
		t.Fatal("type failure carried over to the next invocation")
	}
}

func benchmarkRegisterLoop(b *testing.B, name, source string) {
	b.Run(name, func(b *testing.B) {
		p, r := compileBench(b, source)
		s := newTestSession(r)
		for b.Loop() {
			m := NewVM(nil, s)
			m.TickLimit = 10000000
			if result := m.Run(p); result.Flow != types.FlowReturn {
				b.Fatal(result)
			}
		}
	})
}

// Profile the same result-consuming workloads as bench_differ in the VM.
func BenchmarkBuiltinMemoVM(b *testing.B) {
	data, err := os.ReadFile("../experiments/builtin-memo/corpus.txt")
	if err != nil {
		b.Fatal(err)
	}
	var workloads []struct{ name, code string }
	for line := range strings.SplitSeq(string(data), "\n") {
		name, source, ok := strings.Cut(strings.TrimSpace(line), ": ")
		if ok && !strings.HasPrefix(name, "#") {
			workloads = append(workloads, struct{ name, code string }{name, strings.TrimPrefix(source, "set_thread_mode(0); ")})
		}
	}
	runVMBench(b, workloads)
}

func BenchmarkRegisterBitwise(b *testing.B) {
	for _, op := range []string{"&.", "|.", "^.", "+"} {
		benchmarkRegisterLoop(b, op, "a=-6; for i in [1..2000000] x=a "+op+" i; endfor return x;")
	}
}

var conditionalBodies = []string{
	"if(i%2==0) c=c+1; endif",
	"x=i%1000; if(x>c) c=x; endif",
	"if(#1==#2) c=c+1; endif",
	"if(x>1.0) c=1; endif",
	"if(!c) c=0; endif",
	"c=c+(i>5 ? 1 | 2);",
	"if(i==0 || i>5) c=c+1; endif",
}

func TestRegisterConditional(t *testing.T) {
	for _, body := range conditionalBodies {
		m, f := startRegisterLoop(t, "x=2.0; c=0; for i in [1..30] "+body+" endfor return c;")
		var loop registerLoop
		loop.run(m, f, f.IP)
		if loop.ticks == 0 || f.Locals[loop.next].Int() != 31 {
			t.Errorf("did not batch %s", body)
		}
	}
}

func BenchmarkRegisterConditional(b *testing.B) {
	for _, body := range conditionalBodies {
		benchmarkRegisterLoop(b, body, "x=2.0; c=0; for i in [1..300000] "+body+" endfor return c;")
	}
}

func BenchmarkRegisterComparisons(b *testing.B) {
	for _, tc := range countedComparisons {
		benchmarkRegisterLoop(b, tc.name, tc.source)
	}
}

func BenchmarkDerived(b *testing.B) {
	for _, tc := range []struct{ name, source string }{
		{"arithmetic", "x = 1; for i in [1..10000] x = (x * 3 + i) % 101; endfor return x;"},
		{"list", "x = {}; for i in [1..10000] x = {@x, i}; endfor return x;"},
		{"set", "x = {0,0,0,0}; for i in [1..10000] x[1 + i % 4] = i; endfor return x;"},
		{"map", "x = []; for i in [1..10000] x[i % 1000] = i; endfor return x;"},
		{"string", `x = ""; for i in [1..10000] x = x + "a"; endfor return x;`},
		{"string-prepend", `x = ""; for i in [1..10000] x = "a" + x; endfor return x;`},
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
