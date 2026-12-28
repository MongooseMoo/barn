package vm

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

var lookupVerb = []string{
	`"Return the entry, or the default.";`,
	`{keys, other} = args;`,
	`"One key needs no loop.";`,
	`if (typeof(keys) != LIST)`,
	`return maphaskey(this, keys) ? this[keys] | other;`,
	`endif`,
	`for key in (keys)`,
	`if (maphaskey(this, key))`,
	`return this[key];`,
	`endif`,
	`endfor`,
	`return other;`,
}

// lookupStore is maphaskeyEquivalenceStore with a map prototype whose get verb
// runs code.
func lookupStore(t testing.TB, code []string) *dbstore.Store {
	t.Helper()
	s := maphaskeyEquivalenceStore(t)
	if err := s.Add(dbstore.NewObjectBuilder(1).Build()); err != nil {
		t.Fatal(err)
	}
	if _, ec := s.AddVerb(1, dbstore.NewVerb([]string{"get"}, 0, dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug, dbstore.VerbArgs{}, code)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := s.DirectTxn().DefineProperty(0, "map_proto", dbstore.NewProperty(types.NewObj(1), 0, dbstore.PropRead|dbstore.PropWrite, false, true)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	return s
}

func TestMapLookupVerbReadsOneEntry(t *testing.T) {
	bare := []string{`{k, d} = args;`, `return maphaskey(this, k) ? this[k] | d;`}
	for _, c := range []struct {
		name    string
		verb    []string
		a, b    string
		check   string
		lose    bool
		protect string
		this    types.ObjID
	}{
		{name: "hit", a: `#0.notmap=#0.m:get(3, 0);`, b: `#0.m[8]=1;`, check: `#0.notmap==4`},
		{name: "miss", a: `#0.notmap=#0.m:get(9, {});`, b: `#0.m[8]=1;`, check: `#0.notmap=={}`},
		{name: "local key", a: `k="a"; #0.notmap=#0.m:get(k, 0);`, b: `#0.m[8]=1;`, check: `#0.notmap==1`},
		{name: "property default", a: `#0.notmap=#0.m:get(9, #0.lst);`, b: `#0.m[8]=1;`, check: `#0.notmap=={1,2}`},
		{name: "bare", verb: bare, a: `#0.notmap=#0.m:get(3, 0);`, b: `#0.m[8]=1;`, check: `#0.notmap==4`},
		{name: "hit changed", a: `#0.notmap=#0.m:get(3, 0);`, b: `#0.m[3]=1;`, lose: true},
		{name: "hit removed", a: `#0.notmap=#0.m:get(3, 0);`, b: `#0.m=mapdelete(#0.m, 3);`, lose: true},
		{name: "miss filled", a: `#0.notmap=#0.m:get(9, 0);`, b: `#0.m[9]=1;`, lose: true},
		{name: "map replaced", a: `#0.notmap=#0.m:get(3, 0);`, b: `#0.m=5;`, lose: true},
		{name: "prototype changed", a: `#0.notmap=#0.m:get(3, 0);`, b: `#0.map_proto=#-1;`, lose: true},
		{name: "list key", a: `#0.notmap=#0.m:get({3}, 0);`, b: `#0.m[8]=1;`, lose: true},
		{name: "default runs code", a: `#0.notmap=#0.m:get(3, (#0.map_proto=#1));`, b: `#0.m[8]=1;`, lose: true},
		{name: "whole read too", a: `#0.notmap=#0.m:get(3, 0); #0.lst=mapkeys(#0.m);`, b: `#0.m[8]=1;`, lose: true},
		{name: "called from #0", a: `#0.notmap=#0.m:get(3, 0);`, b: `#0.m[8]=1;`, lose: true, this: 1},
		{name: "protected maphaskey", a: `#0.notmap=#0.m:get(3, 0);`, b: `#0.m[8]=1;`, lose: true, protect: "maphaskey"},
		{name: "protected typeof", a: `#0.notmap=#0.m:get(3, 0);`, b: `#0.m[8]=1;`, lose: true, protect: "typeof"},
		{name: "keeps the map", verb: []string{`{k, d} = args;`, `#0.lst = {this};`, `return maphaskey(this, k) ? this[k] | d;`}, a: `#0.notmap=#0.m:get(3, 0);`, b: `#0.m[8]=1;`, lose: true},
		{name: "other key", verb: []string{`{k, d} = args;`, `return maphaskey(this, k) ? this[d] | d;`}, a: `#0.notmap=#0.m:get(3, 3);`, b: `#0.m[8]=1;`, lose: true},
		{name: "returns the map", verb: []string{`{k, d} = args;`, `return maphaskey(this, k) ? this | d;`}, a: `#0.lst={#0.m:get(3, 3)};`, b: `#0.m[8]=1;`, lose: true},
		{name: "rebinds this", verb: []string{`{this, d} = args;`, `return maphaskey(this, d) ? this[d] | d;`}, a: `#0.notmap=#0.m:get([3 -> 1], 3);`, b: `#0.m[8]=1;`, lose: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			code := c.verb
			if code == nil {
				code = lookupVerb
			}
			s := lookupStore(t, code)
			if c.protect != "" {
				verb := dbstore.NewVerb([]string{"bf_" + c.protect}, 0, dbstore.VerbRead|dbstore.VerbExecute, dbstore.VerbArgs{}, []string{"return " + c.protect + "(@args);"})
				if _, ec := s.AddVerb(0, verb); ec != types.E_NONE {
					t.Fatal(ec)
				}
			}
			a, b := s.BeginSnapshot(0), s.BeginSnapshot(0)
			defer a.Release()
			defer b.Release()
			this := types.ObjNothing
			if c.this != 0 {
				this = 0
			}
			runOnThisWith(t, s, a, this, c.a, func(ctx *task.Context) {
				ctx.ThisObj = this
				if c.protect != "" {
					ctx.ServerOptions = &task.PendingServerOptions{ProtectedBuiltins: map[string]bool{c.protect: true}}
				}
			})
			runOn(t, s, b, c.b)
			if ec := b.Commit(); ec != types.E_NONE {
				t.Fatal(ec)
			}
			ec := a.Commit()
			if c.lose {
				if ec == types.E_NONE || !a.ValidationFailed() {
					t.Fatalf("wanted validation failure, got %v", ec)
				}
				return
			}
			if ec != types.E_NONE {
				t.Fatal(ec, a.Conflicts())
			}
			runOn(t, s, s.DirectTxn(), "if (!("+c.check+")) raise(E_INVARG); endif")
		})
	}
}

// A task that runs out of its budget inside the lookup reports the map as the
// verb's this, so it depends on every entry.
func TestMapLookupVerbOutOfTicksReadsTheMap(t *testing.T) {
	shown := false
	for limit := int64(1); limit < 40; limit++ {
		s := lookupStore(t, lookupVerb)
		a := s.BeginSnapshot(0)
		registry := BuildVMRegistry()
		prog, diagnostics := registry.Compiler().CompileMOO([]string{`#0.lst={}; return #0.m:get(3, 0);`})
		if len(diagnostics) > 0 {
			t.Fatal(diagnostics[0])
		}
		ctx := task.NewContext()
		ctx.Programmer, ctx.Store, ctx.StoreTxn = 0, s, a
		machine := NewVM(s, newTestSession(registry))
		machine.Context, machine.TickLimit = ctx, limit
		machine.Task = task.NewState(1, 0, limit, 1)
		machine.PrepareVerbFrame(prog, types.ObjNothing, 0, 0, "", types.ObjNothing, []types.Value{})
		result := machine.ExecuteLoop()
		exposed := false
		for _, frame := range result.CallStack {
			exposed = exposed || frame.ThisValue.Type() == types.TYPE_MAP
		}
		runOn(t, s, s.DirectTxn(), `#0.m[8]=1;`)
		if ec := a.Commit(); exposed && ec == types.E_NONE {
			t.Fatalf("limit %d: the stack shows a map the task does not depend on", limit)
		}
		shown = shown || exposed
		a.Release()
	}
	if !shown {
		t.Fatal("no limit stopped the task inside the verb")
	}
}

func BenchmarkMapLookupVerb(b *testing.B) {
	s := lookupStore(b, lookupVerb)
	registry := BuildVMRegistry()
	prog, diagnostics := registry.Compiler().CompileMOO([]string{`for i in [1..1000] #0.m:get(3, 0); endfor`})
	if len(diagnostics) > 0 {
		b.Fatal(diagnostics[0])
	}
	session := newTestSession(registry)
	b.ReportAllocs()
	for b.Loop() {
		txn := s.BeginSnapshot(0)
		ctx := task.NewContext()
		ctx.Programmer, ctx.Store, ctx.StoreTxn = 0, s, txn
		machine := NewVM(s, session)
		machine.Context, machine.TickLimit = ctx, 1000000
		machine.Task = task.NewState(1, 0, 1000000, 1)
		machine.PrepareVerbFrame(prog, types.ObjNothing, 0, 0, "", types.ObjNothing, []types.Value{})
		if result := machine.ExecuteLoop(); result.Flow != types.FlowReturn && result.Flow != types.FlowNormal {
			b.Fatal(result.Error)
		}
		txn.Release()
	}
}
