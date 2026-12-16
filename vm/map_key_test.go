package vm

import (
	"fmt"
	"strings"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func mapKeyVMStore(t *testing.T) *dbstore.Store {
	t.Helper()
	store := dbstore.NewStore()
	system := dbstore.NewObjectBuilder(0)
	system.SetFlags(dbstore.FlagRead | dbstore.FlagWrite)
	m := types.NewMap([][2]types.Value{{types.NewStr("a"), types.NewInt(0)}, {types.NewStr("b"), types.NewInt(0)}})
	system.SetProperty("m", dbstore.NewProperty(m, 0, dbstore.PropRead|dbstore.PropWrite, false, true))
	if err := store.Add(system.Build()); err != nil {
		t.Fatalf("store.Add: %v", err)
	}
	return store
}

// runOn runs code to completion in txn, as a task of programmer #0.
func runOn(t *testing.T, store *dbstore.Store, txn *dbstore.StoreTxn, code string) {
	t.Helper()
	runOnThis(t, store, txn, types.ObjNothing, code)
}

// runOnThis is runOn with this bound to thisObj.
func runOnThis(t *testing.T, store *dbstore.Store, txn *dbstore.StoreTxn, thisObj types.ObjID, code string) {
	t.Helper()
	runOnThisWith(t, store, txn, thisObj, code, nil)
}

// runOnThisWith is runOnThis with setup, when not nil, applied to the task's
// context before it runs.
func runOnThisWith(t *testing.T, store *dbstore.Store, txn *dbstore.StoreTxn, thisObj types.ObjID, code string, setup func(*task.Context)) {
	t.Helper()
	registry := BuildVMRegistry()
	prog, diagnostics := registry.Compiler().CompileMOO([]string{code})
	if len(diagnostics) > 0 {
		t.Fatalf("CompileMOO: %v", diagnostics[0])
	}
	ctx := task.NewContext()
	ctx.Programmer = 0
	ctx.Store = store
	ctx.StoreTxn = txn
	if setup != nil {
		setup(ctx)
	}
	machine := NewVM(store, newTestSession(registry))
	machine.Context = ctx
	machine.Task = task.NewState(1, 0, 30000, 1)
	frame := machine.PrepareVerbFrame(prog, thisObj, 0, 0, "", types.ObjNothing, []types.Value{})
	SetLocalBySlot(frame, prog.BuiltinSlots.This, types.NewObj(thisObj))
	if result := machine.ExecuteLoop(); result.Flow != types.FlowReturn && result.Flow != types.FlowNormal {
		t.Fatalf("%q: flow %v: %v", code, result.Flow, result.Error)
	}
}

func entry(t *testing.T, store *dbstore.Store, key string) int64 {
	t.Helper()
	m, ec := store.DirectTxn().PropertyValue(0, "m")
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	v, _ := m.MapGet(types.NewStr(key))
	return v.Int()
}

// Two tasks that read-modify-write different entries of one map property,
// written as MOO, both commit from the same snapshot.
func TestKeyedAssignmentsToDifferentEntriesBothCommit(t *testing.T) {
	store := mapKeyVMStore(t)
	ta, tb := store.BeginSnapshot(0), store.BeginSnapshot(0)
	defer ta.Release()
	defer tb.Release()
	runOn(t, store, ta, `#0.m["a"] = #0.m["a"] + 1;`)
	runOn(t, store, tb, `#0.m["b"] = #0.m["b"] + 1;`)
	if ec := ta.Commit(); ec != types.E_NONE {
		t.Fatalf("first commit: %v %v", ec, ta.Conflicts())
	}
	if ec := tb.Commit(); ec != types.E_NONE {
		t.Fatalf("second commit: %v %v", ec, tb.Conflicts())
	}
	if a, b := entry(t, store, "a"), entry(t, store, "b"); a != 1 || b != 1 {
		t.Fatalf("a = %d, b = %d; want 1 and 1", a, b)
	}
}

// The same entry, or a whole-value read-modify-write, still conflicts.
func TestKeyedAssignmentConflictsWithTheSameEntryAndWithAWholeWrite(t *testing.T) {
	for _, other := range []string{
		`#0.m["a"] = #0.m["a"] + 1;`,
		`x = #0.m; x["b"] = equal(x, ["a" -> 0, "b" -> 0]); #0.m = x;`,
	} {
		t.Run(other, func(t *testing.T) {
			store := mapKeyVMStore(t)
			ta, tb := store.BeginSnapshot(0), store.BeginSnapshot(0)
			defer ta.Release()
			defer tb.Release()
			runOn(t, store, ta, `#0.m["a"] = #0.m["a"] + 1;`)
			runOn(t, store, tb, other)
			if ec := ta.Commit(); ec != types.E_NONE {
				t.Fatalf("first commit: %v %v", ec, ta.Conflicts())
			}
			if ec := tb.Commit(); ec == types.E_NONE || !tb.ValidationFailed() {
				t.Fatalf("second commit = %v; want a lost validation", ec)
			}
			if a, b := entry(t, store, "a"), entry(t, store, "b"); a != 1 || b != 0 {
				t.Fatalf("failed commit changed map: a=%d b=%d", a, b)
			}
		})
	}
}

func TestKeyedAssignmentMergesDisjointAliasWrite(t *testing.T) {
	store := mapKeyVMStore(t)
	ta, tb := store.BeginSnapshot(0), store.BeginSnapshot(0)
	defer ta.Release()
	defer tb.Release()
	runOn(t, store, ta, `#0.m["a"] = #0.m["a"] + 1;`)
	runOn(t, store, tb, `x = #0.m; x["b"] = 5; #0.m = x;`)
	if ec := ta.Commit(); ec != types.E_NONE {
		t.Fatal(ec, ta.Conflicts())
	}
	if ec := tb.Commit(); ec != types.E_NONE {
		t.Fatal(ec, tb.Conflicts())
	}
	if a, b := entry(t, store, "a"), entry(t, store, "b"); a != 1 || b != 5 {
		t.Fatalf("merged map: a=%d b=%d, want 1 and 5", a, b)
	}
}

// The map is captured before evaluating an index expression that writes it.
// Those side effects must not hide the captured entry's snapshot dependency.
func TestKeyedReadCapturedBeforeIndexWriteConflicts(t *testing.T) {
	store := mapKeyVMStore(t)
	ta, tb := store.BeginSnapshot(0), store.BeginSnapshot(0)
	defer ta.Release()
	defer tb.Release()
	runOn(t, store, tb, `x = #0.m["b"]; #0.m["a"] = 11;`)
	if ec := tb.Commit(); ec != types.E_NONE {
		t.Fatalf("first commit: %v %v", ec, tb.Conflicts())
	}
	runOn(t, store, ta, `x = #0.m[(#0.m["a"] = 2) == 2 ? "a" | "a"]; #0.m["b"] = x + 2;`)
	if ec := ta.Commit(); ec == types.E_NONE || !ta.ValidationFailed() {
		t.Fatalf("second commit = %v; want a lost validation", ec)
	}
}

// An entry written before capture is our own value; a second write during
// index evaluation must not make it depend on the original snapshot entry.
func TestKeyedReadCapturedAfterOwnWriteRemainsIndependent(t *testing.T) {
	store := mapKeyVMStore(t)
	ta, tb := store.BeginSnapshot(0), store.BeginSnapshot(0)
	defer ta.Release()
	defer tb.Release()
	runOn(t, store, tb, `x = #0.m["b"]; #0.m["a"] = 11;`)
	if ec := tb.Commit(); ec != types.E_NONE {
		t.Fatalf("first commit: %v %v", ec, tb.Conflicts())
	}
	runOn(t, store, ta, `#0.m["a"] = 2; x = #0.m[(#0.m["a"] = 3) == 3 ? "a" | "a"]; #0.m["b"] = x;`)
	if ec := ta.Commit(); ec != types.E_NONE {
		t.Fatalf("second commit: %v %v", ec, ta.Conflicts())
	}
	if a, b := entry(t, store, "a"), entry(t, store, "b"); a != 3 || b != 2 {
		t.Fatalf("a = %d, b = %d; want 3 and 2", a, b)
	}
}

// A keyed read of one entry does not conflict with a write of another.
func TestKeyedReadOfOneEntryIgnoresAWriteToAnother(t *testing.T) {
	store := mapKeyVMStore(t)
	ta, tb := store.BeginSnapshot(0), store.BeginSnapshot(0)
	defer ta.Release()
	defer tb.Release()
	runOn(t, store, ta, `#0.m["b"] = 7;`)
	runOn(t, store, tb, `x = #0.m["a"]; #0.m["b"] = x + 9;`)
	if ec := ta.Commit(); ec != types.E_NONE {
		t.Fatalf("first commit: %v", ec)
	}
	// tb also wrote b: that is a blind keyed write, so it commits after ta and
	// its value wins, exactly as if it ran second.
	if ec := tb.Commit(); ec != types.E_NONE {
		t.Fatalf("second commit: %v %v", ec, tb.Conflicts())
	}
	if b := entry(t, store, "b"); b != 9 {
		t.Fatalf("b = %d, want 9", b)
	}
}

// The outer assignment captures its map before evaluating the RHS. A nested
// assignment can replace that slot, but the outer writeback still uses its
// captured base. It must therefore become a whole-property write: otherwise a
// later keyed rebase would retain the RHS mutation or another task's new key.
// These evaluation results were verified through the managed WSL Toast oracle.
func TestKeyedAssignmentCapturedBeforeRHSWriteUsesWholeDependency(t *testing.T) {
	for _, test := range []struct {
		name, code string
		want       int64
	}{
		{"keyed-rhs", `r=(#0.m["a"]=(#0.m["b"]=5)); if (r != 5 || #0.m["a"] != 5 || #0.m["b"] != 0) raise(E_INVARG); endif`, 5},
		// The nested whole write already supplies a whole dependency. This
		// variant checks evaluation semantics; keyed-rhs isolates the guard.
		{"whole-rhs", `r=(#0.m["a"]=(#0.m=["a"->2,"b"->3])["b"]); if (r != 3 || #0.m["a"] != 3 || #0.m["b"] != 0) raise(E_INVARG); endif`, 3},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, concurrent := range []bool{false, true} {
				name := "captured-value"
				if concurrent {
					name = "new-key-conflicts"
				}
				t.Run(name, func(t *testing.T) {
					store := mapKeyVMStore(t)
					writer, other := store.BeginSnapshot(0), store.BeginSnapshot(0)
					defer writer.Release()
					defer other.Release()
					runOn(t, store, writer, test.code)
					if concurrent {
						// Neither RHS nor its assertions touch c. For keyed-rhs, only
						// real VM writeback can supply the required whole dependency.
						runOn(t, store, other, `#0.m["c"]=7;`)
						if ec := other.Commit(); ec != types.E_NONE {
							t.Fatalf("other commit: %v %v", ec, other.Conflicts())
						}
						if ec := writer.Commit(); ec == types.E_NONE || !writer.ValidationFailed() {
							t.Fatalf("captured write commit=%v conflicts=%v; want lost whole-property validation", ec, writer.Conflicts())
						}
						if a, b, c := entry(t, store, "a"), entry(t, store, "b"), entry(t, store, "c"); a != 0 || b != 0 || c != 7 {
							t.Fatalf("failed write leaked: a=%d b=%d c=%d", a, b, c)
						}
						return
					}
					if ec := writer.Commit(); ec != types.E_NONE {
						t.Fatalf("captured write commit: %v %v", ec, writer.Conflicts())
					}
					if a, b := entry(t, store, "a"), entry(t, store, "b"); a != test.want || b != 0 {
						t.Fatalf("a=%d b=%d; want captured base with a=%d b=0", a, b, test.want)
					}
				})
			}
		})
	}
}

// Each assignment fits its snapshot's quota, but commit must check the merged
// map too (max_map_value_bytes, as Toast OP_INDEXSET checks a map). A rejected
// merge leaves the first update intact; a serial retry then
// encounters the ordinary VM assignment quota rather than publishing an oversize
// value. This is a value-size contract, independent of Elle serializability.
func TestKeyedMapRebaseRespectsTaskValueQuota(t *testing.T) {
	for _, test := range []struct {
		name  string
		spare int
	}{
		{name: "below-limit", spare: 1},
		{name: "at-limit", spare: 0}, // Toast OP_INDEXSET refuses only more than max_map_value_bytes
		{name: "above-limit", spare: -1},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := mapKeyVMStore(t)
			initial, ec := store.DirectTxn().PropertyValue(0, "m")
			if ec != types.E_NONE {
				t.Fatal(ec)
			}
			keyA, keyB := types.NewStr("a"), types.NewStr("b")
			valueA, valueB := strings.Repeat("a", 64), strings.Repeat("b", 64)
			first := initial.MapSet(keyA, types.NewStr(valueA))
			second := initial.MapSet(keyB, types.NewStr(valueB))
			merged := first.MapSet(keyB, types.NewStr(valueB))
			limit := types.ValueBytes(merged) + test.spare
			if types.ValueBytes(first) > limit || types.ValueBytes(second) > limit {
				t.Fatal("fixture assignments do not individually fit the task quota")
			}
			ta, tb := store.BeginSnapshot(0), store.BeginSnapshot(0)
			defer ta.Release()
			defer tb.Release()
			for _, assignment := range []struct {
				txn   *dbstore.StoreTxn
				key   string
				value string
			}{
				{txn: ta, key: "a", value: valueA},
				{txn: tb, key: "b", value: valueB},
			} {
				ctx := task.NewContext()
				ctx.StoreTxn = assignment.txn
				ctx.ServerOptions = &task.PendingServerOptions{MaxMapValueBytes: limit, MaxConcatCatchable: true}
				result := runBytecodeProgram(t, fmt.Sprintf(`#0.m[%q]=%q; return 1;`, assignment.key, assignment.value), store, ctx)
				if result.Flow != types.FlowReturn || result.Val.Int() != 1 {
					t.Fatalf("initial %s assignment = %+v; want successful staging", assignment.key, result)
				}
			}
			if ec := ta.Commit(); ec != types.E_NONE {
				t.Fatalf("first commit = %v, conflicts %v", ec, ta.Conflicts())
			}
			want := merged
			if test.spare >= 0 {
				if ec := tb.Commit(); ec != types.E_NONE {
					t.Fatalf("below-limit merge = %v, conflicts %v", ec, tb.Conflicts())
				}
			} else {
				if ec := tb.Commit(); ec != types.E_INVARG || !tb.ValidationFailed() {
					t.Fatalf("oversize merge = %v, validationFailed=%v; want retryable E_INVARG", ec, tb.ValidationFailed())
				}
				conflicts := tb.Conflicts()
				if len(conflicts) != 1 || conflicts[0].Kind != dbstore.ConflictMapKey || conflicts[0].ObjID != 0 || conflicts[0].Name != "m" {
					t.Fatalf("oversize merge conflicts = %+v; want one map-key conflict on #0.m", conflicts)
				}
				want = first
				retry := store.BeginSnapshot(0)
				defer retry.Release()
				ctx := task.NewContext()
				ctx.StoreTxn = retry
				ctx.ServerOptions = &task.PendingServerOptions{MaxMapValueBytes: limit, MaxConcatCatchable: true}
				result := runBytecodeProgram(t, fmt.Sprintf(`#0.m["b"]=%q; return 1;`, valueB), store, ctx)
				if result.Flow != types.FlowException || result.Error != types.E_QUOTA {
					t.Fatalf("serial retry = %+v; want E_QUOTA", result)
				}
				if retry.HasWrites() {
					t.Fatal("quota-rejected serial assignment staged a write")
				}
			}
			actual, ec := store.DirectTxn().PropertyValue(0, "m")
			if ec != types.E_NONE || !actual.Identical(want) || types.ValueBytes(actual) > limit {
				t.Fatalf("published map = %v, error=%v, bytes=%d, limit=%d; want %v within limit", actual, ec, types.ValueBytes(actual), limit, want)
			}
		})
	}
}

func TestKeyedMapRebaseRechecksWaifSizeInFreshAttempt(t *testing.T) {
	store := mapKeyVMStore(t)
	waif := types.NewWaif(0, 0)
	initial, ec := store.DirectTxn().PropertyValue(0, "m")
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	initial = initial.MapSet(types.NewStr("waif"), waif)
	if ec := store.DirectTxn().SetPropertyValue(0, "m", initial); ec != types.E_NONE {
		t.Fatal(ec)
	}
	left, right := store.BeginSnapshot(0), store.BeginSnapshot(0)
	defer left.Release()
	defer right.Release()
	run := func(tx *dbstore.StoreTxn, key string) {
		t.Helper()
		ctx := task.NewContext()
		ctx.StoreTxn = tx
		ctx.ServerOptions = &task.PendingServerOptions{MaxMapValueBytes: 1024, MaxConcatCatchable: true}
		got := runBytecodeProgram(t, fmt.Sprintf(`#0.m[%q]=42; return 1;`, key), store, ctx)
		if got.Flow != types.FlowReturn || got.Val.Int() != 1 {
			t.Fatalf("assignment %q = %+v, want successful staging", key, got)
		}
	}
	run(left, "a")
	run(right, "b")
	if ec := left.Commit(); ec != types.E_NONE {
		t.Fatalf("first commit: %v", ec)
	}
	if ec := right.Commit(); ec != types.E_INVARG || !right.ValidationFailed() {
		t.Fatalf("stale map combination = %v, validation failed = %t", ec, right.ValidationFailed())
	}
	retry := store.BeginSnapshot(0)
	defer retry.Release()
	run(retry, "b")
	if ec := retry.Commit(); ec != types.E_NONE {
		t.Fatalf("fresh commit: %v", ec)
	}
	published, ec := store.DirectTxn().PropertyValue(0, "m")
	want := initial.MapSet(types.NewStr("a"), types.NewInt(42)).MapSet(types.NewStr("b"), types.NewInt(42))
	if ec != types.E_NONE || !published.Identical(want) {
		t.Fatalf("published = %v (%v), want %v", published, ec, want)
	}
}

// playerStateStore gives #0 a property "state": a map keyed by player objects,
// holding an entry for each of present.
func playerStateStore(t *testing.T, present ...types.ObjID) *dbstore.Store {
	t.Helper()
	store := dbstore.NewStore()
	system := dbstore.NewObjectBuilder(0)
	system.SetFlags(dbstore.FlagRead | dbstore.FlagWrite)
	pairs := [][2]types.Value{}
	for _, who := range present {
		pairs = append(pairs, [2]types.Value{types.NewObj(who), types.NewInt(1)})
	}
	system.SetProperty("state", dbstore.NewProperty(types.NewMap(pairs), 0, dbstore.PropRead|dbstore.PropWrite, false, true))
	if err := store.Add(system.Build()); err != nil {
		t.Fatalf("store.Add: %v", err)
	}
	return store
}

// playerState returns #0.state[who], and whether the entry exists.
func playerState(t *testing.T, store *dbstore.Store, who types.ObjID) (int64, bool) {
	t.Helper()
	m, ec := store.DirectTxn().PropertyValue(0, "state")
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	v, ok := m.MapGet(types.NewObj(who))
	return v.Int(), ok
}

// catchReadState is the per-player update as deployed in Mongoose: a catch-form
// keyed read that yields 0 for a player with no entry, a change to the local,
// and a keyed write back.
func catchReadState(who types.ObjID) string {
	return fmt.Sprintf("who = #%d; s = `this.state[who] ! E_RANGE => 0'; s = s + 1; this.state[who] = s;", who)
}

// Two players' tasks update their own entries of a player-keyed map through the
// deployed catch-form read: neither depends on the other's entry, whether the
// entries exist or are being inserted, so both commit from one snapshot.
func TestCatchReadOfObjectKeyedEntriesForDifferentPlayersBothCommit(t *testing.T) {
	for _, test := range []struct {
		name    string
		present []types.ObjID
		want    int64
	}{
		{name: "present", present: []types.ObjID{5, 6}, want: 2},
		{name: "absent", want: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := playerStateStore(t, test.present...)
			ta, tb := store.BeginSnapshot(0), store.BeginSnapshot(0)
			defer ta.Release()
			defer tb.Release()
			runOnThis(t, store, ta, 0, catchReadState(5))
			runOnThis(t, store, tb, 0, catchReadState(6))
			if ec := ta.Commit(); ec != types.E_NONE {
				t.Fatalf("first commit: %v %v", ec, ta.Conflicts())
			}
			if ec := tb.Commit(); ec != types.E_NONE {
				t.Fatalf("second commit: %v %v", ec, tb.Conflicts())
			}
			for _, who := range []types.ObjID{5, 6} {
				if v, ok := playerState(t, store, who); !ok || v != test.want {
					t.Fatalf("state[#%d] = %d (present %v); want %d", who, v, ok, test.want)
				}
			}
		})
	}
}

// Two tasks updating the same player's entry, present or being inserted, both
// depend on that entry: the second to commit loses validation.
func TestCatchReadOfTheSameObjectKeyedEntryConflicts(t *testing.T) {
	for _, test := range []struct {
		name    string
		present []types.ObjID
		want    int64
	}{
		{name: "present", present: []types.ObjID{5}, want: 2},
		{name: "absent", want: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := playerStateStore(t, test.present...)
			ta, tb := store.BeginSnapshot(0), store.BeginSnapshot(0)
			defer ta.Release()
			defer tb.Release()
			runOnThis(t, store, ta, 0, catchReadState(5))
			runOnThis(t, store, tb, 0, catchReadState(5))
			if ec := ta.Commit(); ec != types.E_NONE {
				t.Fatalf("first commit: %v %v", ec, ta.Conflicts())
			}
			if ec := tb.Commit(); ec == types.E_NONE || !tb.ValidationFailed() {
				t.Fatalf("second commit = %v; want a lost validation", ec)
			}
			if v, ok := playerState(t, store, 5); !ok || v != test.want {
				t.Fatalf("state[#5] = %d (present %v); want %d", v, ok, test.want)
			}
		})
	}
}

// The old alias spelling observes the same single key as the direct spelling.
func TestPrivateMapReadOfObjectKeyedStateCommutesAcrossPlayers(t *testing.T) {
	oldShape := func(who types.ObjID) string {
		return fmt.Sprintf("who = #%d; states = this.state; s = maphaskey(states, who) ? states[who] | 0; s = s + 1; this.state[who] = s;", who)
	}
	store := playerStateStore(t, 5, 6)
	ta, tb := store.BeginSnapshot(0), store.BeginSnapshot(0)
	defer ta.Release()
	defer tb.Release()
	runOnThis(t, store, ta, 0, oldShape(5))
	runOnThis(t, store, tb, 0, oldShape(6))
	if ec := ta.Commit(); ec != types.E_NONE {
		t.Fatalf("first commit: %v %v", ec, ta.Conflicts())
	}
	if ec := tb.Commit(); ec != types.E_NONE {
		t.Fatalf("second commit: %v %v", ec, tb.Conflicts())
	}
	for _, who := range []types.ObjID{5, 6} {
		if v, ok := playerState(t, store, who); !ok || v != 2 {
			t.Fatalf("state[#%d]=%d, present %v", who, v, ok)
		}
	}
}
