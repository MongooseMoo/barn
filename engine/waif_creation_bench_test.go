package engine

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func BenchmarkWaifCreate50k(b *testing.B) {
	store := dbstore.NewStore()
	for id := range types.ObjID(2) {
		obj := dbstore.NewObjectBuilder(id)
		obj.SetOwner(0)
		obj.SetFlags(dbstore.FlagWizard | dbstore.FlagProgrammer | dbstore.FlagRead | dbstore.FlagWrite | dbstore.FlagFertile)
		if err := store.Add(obj.Build()); err != nil {
			b.Fatal(err)
		}
	}
	for _, option := range []struct {
		object types.ObjID
		name   string
		value  types.Value
	}{
		{0, "server_options", types.NewObj(1)},
		{1, "fg_ticks", types.NewInt(100000000)},
		{1, "fg_seconds", types.NewInt(60)},
	} {
		if ec := store.DirectTxn().DefineProperty(option.object, option.name, dbstore.NewProperty(option.value, 0, dbstore.PropRead, false, true)); ec != types.E_NONE {
			b.Fatal(ec)
		}
	}
	rt := NewRuntime(store)
	b.Cleanup(rt.Stop)
	source := []string{
		"c = create(#1);",
		`add_verb(c, {player, "rxd", "make"}, {"this", "none", "this"});`,
		`set_verb_code(c, "make", {"n = 0; for i in [1..50000]; w = new_waif(); n = n + 1; endfor; return n;"});`,
		"r = c:make(); recycle(c); return r;",
	}
	b.ReportAllocs()
	for b.Loop() {
		out := rt.Eval(0, source)
		if out.Panic != nil || out.Result.Flow != types.FlowReturn || out.Result.Val.Int() != 50000 {
			b.Fatalf("WAIF creation: %+v", out)
		}
	}
}
