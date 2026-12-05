package engine

import (
	"testing"

	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/types"
)

func TestRecycleAnonymousParentAdoptsReparentedChild(t *testing.T) {
	store := newConflictTestStore(t)
	rt := newTestRuntimeWithWorkersAndBuiltins(t, store, config.DefaultOptions(), 1)
	src := `
g1 = create(#-1);
g2 = create(#-1);
add_property(g2, "kept", 2, {#0, "rc"});
p = create({g1, g2});
p.a = 1;
add_property(p, "lost", 17, {#0, "rc"});
a = create(p, #0, 1);
a.kept = 42;
recycle(p);
try
  lost = a.lost;
except error (ANY)
  lost = error[1];
endtry
return {valid(a), parents(a) == {g1, g2}, lost, a.kept};
`
	result := runSuspendOrderTask(t, rt, src).Result
	want := types.NewList([]types.Value{types.NewInt(1), types.NewInt(1), types.NewErr(types.E_PROPNF), types.NewInt(42)})
	if result.Flow != types.FlowReturn || !result.Val.Equal(want) {
		t.Fatalf("recycle result = %+v, want %v", result, want)
	}
}
