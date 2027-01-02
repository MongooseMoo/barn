package engine

import (
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// A whole-store read does not hold up other tasks: one commits while the slice
// that made the read is still running. If that commit changed the answer, the
// slice runs again and sees the new one.
func TestAnotherTaskCommitsDuringWholeStoreReads(t *testing.T) {
	for _, test := range []struct {
		name, read, want string
		other            func(*dbstore.StoreTxn) types.ErrorCode
		attempts         int
	}{
		{"owned, unrelated", `length(owned_objects(#0))`, "{3}", nil, 1},
		{"owned, late object", `length(owned_objects(#0))`, "{4}", createProbe, 2},
		{"named, late object", `length(locate_by_name("probe"))`, "{1}", createProbe, 2},
		{"recycled, late hole", `recycled_objects()`, "{{#2}}", recycleProbe, 2},
		{"next recycled, late hole", `next_recycled_object()`, "{#2}", recycleProbe, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := newBoundaryTestStore(t)
			for id := types.ObjID(store.DirectTxn().MaxObject() + 1); id <= 2; id++ {
				if err := store.Add(dbstore.NewObject(id, 0)); err != nil {
					t.Fatal(err)
				}
			}
			calls, committed := 0, false
			other := builtins.BuiltinFunc(func(*builtins.Execution, []types.Value) types.Result {
				if calls++; calls > 1 {
					return types.Ok(types.NewInt(0))
				}
				done := make(chan types.ErrorCode, 1)
				go func() {
					tx := store.BeginSnapshot(0)
					defer tx.Release()
					if test.other != nil {
						if code := test.other(tx); code != types.E_NONE {
							done <- code
							return
						}
					}
					if code := tx.SetPropertyValue(0, "read_value", types.NewInt(7)); code != types.E_NONE {
						done <- code
						return
					}
					done <- tx.Commit()
				}()
				select {
				case code := <-done:
					committed = code == types.E_NONE
				case <-time.After(3 * time.Second):
				}
				return types.Ok(types.NewInt(0))
			})
			rt := newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{}, 1, testBuiltinSlot("another_task_commits", 0, 0, nil, &other))
			defer rt.Stop()
			ticks, seconds := foregroundTaskLimits(nil)
			reading := NewTaskFull(3130, 0, compileTestProgram(t, rt.registry, `n = `+test.read+`; another_task_commits(); #0.write_value = {n}; return n;`), ticks, seconds)
			makeTestWizard(reading.Context, store)
			if err := rt.runTask(reading); err != nil {
				t.Fatal(err)
			}
			if !committed || calls != test.attempts {
				t.Fatalf("other task committed = %v, attempts = %d, want true, %d; result %+v", committed, calls, test.attempts, reading.Result)
			}
			value, code := store.DirectTxn().PropertyValue(0, "write_value")
			if reading.Result.Flow != types.FlowReturn || code != types.E_NONE || value.String() != test.want {
				t.Fatalf("result = %+v, published %v (%v), want %s", reading.Result, value, code, test.want)
			}
			if store.CommitEscalations() != 0 {
				t.Fatalf("escalations = %d, want none", store.CommitEscalations())
			}
			assertCommitGateReleased(t, store)
		})
	}
}

func createProbe(tx *dbstore.StoreTxn) types.ErrorCode {
	id, code := tx.CreateObject(nil, 0)
	if code != types.E_NONE {
		return code
	}
	return tx.SetObjectName(id, "probe")
}

func recycleProbe(tx *dbstore.StoreTxn) types.ErrorCode {
	code := tx.RecycleObject(2, nil)
	return code
}

// A slice that reads the whole store and then changes it, staged or under the
// gate, sees its own changes and does not conflict with them.
func TestWholeStoreReadsBeforeAndAfterOwnChanges(t *testing.T) {
	rt := NewRuntime(protectedRedirectStore(t))
	defer rt.Stop()
	got := rt.EvalCommandOutput(2, `
all = {}; base = {length(owned_objects(player)), length(recycled_objects())};
a = create(#-1); b = create(#-1); c = create(#-1); a.name = "scan probe";
all = {@all, owned_objects(player)[$ - 2..$] == {a, b, c}, locate_by_name("scan probe") == {a}};
recycle(b);
all = {@all, b in recycled_objects() != 0, next_recycled_object(b) == b, !(b in owned_objects(player))};
chparent(c, a);
all = {@all, owned_objects(player)[$ - 1..$] == {a, c}, locate_by_name("scan probe") == {a}, next_recycled_object(b) == b, b in recycled_objects() != 0};
d = create(a); recycle(c);
all = {@all, owned_objects(player)[$ - 1..$] == {a, d}, c in recycled_objects() != 0};
recycle(d); recycle(a); reset_max_object();
all = {@all, {length(owned_objects(player)), length(recycled_objects())} == base};
return all;`)
	if want := "{1, {1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1}}"; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}
