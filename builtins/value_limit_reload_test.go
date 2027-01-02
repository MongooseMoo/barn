package builtins

import (
	"math"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// newValueLimitReloadExecution returns a wizard execution whose session has
// cached generous committed value limits, and whose task has then lowered
// max_list_value_bytes and max_map_value_bytes to 1100 and called
// load_server_options() without committing.
func newValueLimitReloadExecution(t *testing.T) *Execution {
	t.Helper()
	store := dbstore.NewStore()
	root := dbstore.NewObjectBuilder(0)
	root.SetProperty("server_options", dbstore.NewProperty(types.NewObj(1), 0, dbstore.PropRead, false, true))
	if err := store.Add(root.Build()); err != nil {
		t.Fatal(err)
	}
	options := dbstore.NewObjectBuilder(1)
	for _, name := range []string{"max_list_value_bytes", "max_map_value_bytes", "max_concat_catchable"} {
		options.SetProperty(name, dbstore.NewProperty(types.NewInt(1000000), 0, dbstore.PropRead|dbstore.PropWrite, false, true))
	}
	if err := store.Add(options.Build()); err != nil {
		t.Fatal(err)
	}
	ctx := newTestExecution()
	ctx.Store = store
	setProgrammerWizard(ctx.Context, true)
	ctx.Session.LoadServerOptionsFromStore(store)
	ctx.StoreTxn = store.BeginSnapshot(0)
	t.Cleanup(ctx.StoreTxn.Release)
	for _, name := range []string{"max_list_value_bytes", "max_map_value_bytes"} {
		if err := ctx.StoreTxn.SetPropertyValue(1, name, types.NewInt(1100)); err != types.E_NONE {
			t.Fatalf("set %s: %s", name, err)
		}
	}
	if result := admitTestBuiltin("load_server_options", ctx, nil); !result.IsNormal() {
		t.Fatalf("load_server_options: %+v", result)
	}
	return ctx
}

func intRange(n int) []types.Value {
	values := make([]types.Value, n)
	for i := range values {
		values[i] = types.NewInt(int64(i + 1))
	}
	return values
}

func assertQuota(t *testing.T, call string, result types.Result) {
	t.Helper()
	if result.Flow != types.FlowException || result.Error != types.E_QUOTA {
		t.Fatalf("%s: flow %v error %s, want E_QUOTA", call, result.Flow, result.Error)
	}
}

// Toast list.cc bf_setremove checks the result against the cached
// max_list_value_bytes, which load_server_options() has just refreshed in
// the same task (conformance server/limits.yaml
// setremove_fails_if_result_too_large).
func TestSetremoveUsesSameTaskReloadedListLimit(t *testing.T) {
	ctx := newValueLimitReloadExecution(t)
	list := types.NewList(intRange(1000))
	assertQuota(t, "setremove(list, 1)", admitTestBuiltin("setremove", ctx, []types.Value{list, types.NewInt(1)}))
}

// Toast list.cc bf_setremove checks the returned list even when the value
// is absent and the list comes back unchanged.
func TestSetremoveAbsentValueStillChecksListLimit(t *testing.T) {
	ctx := newValueLimitReloadExecution(t)
	list := types.NewList(intRange(1000))
	assertQuota(t, `setremove(list, "absent")`, admitTestBuiltin("setremove", ctx, []types.Value{list, types.NewStr("absent")}))
}

func TestMapmergeBulkOrderAndAllocation(t *testing.T) {
	ctx := newTestExecution()
	left := types.NewMap([][2]types.Value{
		{types.NewStr("Key"), types.NewAnon(3)}, {types.NewInt(-1), types.NewInt(7)},
	})
	right := types.NewMap([][2]types.Value{
		{types.NewStr("KEY"), types.NewInt(4)}, {types.NewFloat(1), types.NewInt(5)},
		{types.NewFloat(math.NaN()), types.NewInt(6)},
	})
	check := func(patch types.Value) {
		t.Helper()
		want := left
		for _, pair := range patch.Pairs() {
			want = want.MapSet(pair[0], pair[1])
		}
		got := builtinMapmerge(ctx, []types.Value{left, patch})
		// Identical checks insertion order and the exact spelling of keys.
		if got.IsError() || !got.Val.Identical(want) || types.ValueBytes(got.Val) != types.ValueBytes(want) ||
			got.Val.MayHoldFinalizable() != want.MayHoldFinalizable() || !left.MayHoldFinalizable() {
			t.Fatalf("merge with %v = %v, want %v", patch, got, want)
		}
	}
	for _, size := range []int{0, 128} {
		for i := size; i > 0; i-- {
			key := types.NewInt(int64(i))
			left = left.MapSet(key, types.NewInt(0))
			right = right.MapSet(key, key)
		}
		check(right)
		if size > 0 {
			args := []types.Value{left, right.MapDelete(types.NewFloat(math.NaN()))}
			n := testing.AllocsPerRun(10, func() { builtinMapmerge(ctx, args) })
			t.Logf("merge with %d overlapping integers used %g allocations", size, n)
			if n >= float64(size) {
				t.Fatalf("merging %d entries used %g allocations", size, n)
			}
		}
	}
	check(types.NewEmptyMap())
	check(types.NewMap([][2]types.Value{{types.NewStr("KEY"), types.NewInt(2)}}))
	check(types.NewMap([][2]types.Value{{types.NewInt(999), types.NewInt(3)}, {types.NewInt(777), types.NewInt(4)}}))
}

func TestMapmergeUsesSameTaskReloadedMapLimit(t *testing.T) {
	ctx := newValueLimitReloadExecution(t)
	left := types.NewEmptyMap()
	right := types.NewEmptyMap()
	for i, value := range intRange(200) {
		if i%2 == 0 {
			left = left.MapSet(value, value)
		} else {
			right = right.MapSet(value, value)
		}
	}
	assertQuota(t, "mapmerge(left, right)", admitTestBuiltin("mapmerge", ctx, []types.Value{left, right}))
}

// Toast list.cc bf_setadd checks the list it returns even when the value was
// already present.
func TestSetaddChecksAnUnchangedList(t *testing.T) {
	list := types.NewList([]types.Value{types.NewStr("long enough"), types.NewInt(1)})
	ctx := newTestExecution()
	limits := &task.PendingServerOptions{MaxListValueBytes: ValueBytes(list) - 1, MaxConcatCatchable: true}
	ctx.PendingEffects = []task.PendingEffect{{Kind: task.PendingEffectServerOptions, ServerOptions: limits}}
	args := []types.Value{list, types.NewInt(1)}
	assertQuota(t, "setadd", admitTestBuiltin("setadd", ctx, args))
	limits.MaxListValueBytes++
	if result := admitTestBuiltin("setadd", ctx, args); !result.IsNormal() || !result.Val.Equal(list) {
		t.Fatalf("setadd at the limit = %+v, want the list", result)
	}
}
