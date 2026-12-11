package builtins

import (
	"fmt"
	"slices"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func stageLoadedMove(t testing.TB, ctx *Execution, what, where types.ObjID, position int64) {
	t.Helper()
	if _, code := ApplyMoveLifecycle(ctx, types.NewObj(what), types.NewObj(where), position); code != types.E_NONE {
		t.Fatalf("stage move #%d to #%d: %s", what, where, code)
	}
}

func TestLoadedMoveCommutesWithInteriorMove(t *testing.T) {
	ctx, store := newMoveTestContext(t)
	from, to := createMoveTestObject(t, store), createMoveTestObject(t, store)
	bag := createMoveTestObject(t, store)
	left, right := createMoveTestObject(t, store), createMoveTestObject(t, store)
	bead, first := createMoveTestObject(t, store), createMoveTestObject(t, store)
	for _, edge := range [][2]types.ObjID{{bag, from}, {left, bag}, {right, bag}, {bead, left}, {first, to}} {
		if code := store.DirectTxn().MoveObject(edge[0], edge[1], 0); code != types.E_NONE {
			t.Fatalf("setup move %v: %s", edge, code)
		}
	}
	bagMove := store.BeginSnapshot(0)
	defer bagMove.Release()
	ctx.StoreTxn = bagMove
	stageLoadedMove(t, ctx, bag, to, 1)
	interiorMove := store.BeginSnapshot(0)
	defer interiorMove.Release()
	ctx.StoreTxn = interiorMove
	stageLoadedMove(t, ctx, bead, right, 0)
	if code := interiorMove.Commit(); code != types.E_NONE {
		t.Fatalf("interior commit: %s", code)
	}
	if code := bagMove.Commit(); code != types.E_NONE {
		t.Fatalf("bag commit: %s", code)
	}
	for _, check := range []struct {
		container types.ObjID
		contents  []types.ObjID
	}{{from, nil}, {to, []types.ObjID{bag, first}}, {bag, []types.ObjID{left, right}}, {left, nil}, {right, []types.ObjID{bead}}} {
		got, code := store.DirectTxn().Contents(check.container)
		if code != types.E_NONE || !slices.Equal(got, check.contents) {
			t.Fatalf("contents of #%d = %v (%s), want %v", check.container, got, code, check.contents)
		}
	}
}

func TestLoadedMoveCommutesWithSameDestination(t *testing.T) {
	ctx, store := newMoveTestContext(t)
	first, second := createMoveTestObject(t, store), createMoveTestObject(t, store)
	dest := createMoveTestObject(t, store)
	one, two := store.BeginSnapshot(0), store.BeginSnapshot(0)
	defer one.Release()
	defer two.Release()
	ctx.StoreTxn = one
	stageLoadedMove(t, ctx, first, dest, 0)
	ctx.StoreTxn = two
	stageLoadedMove(t, ctx, second, dest, 1)
	if code := one.Commit(); code != types.E_NONE {
		t.Fatalf("first commit: %s", code)
	}
	if code := two.Commit(); code != types.E_NONE {
		t.Fatalf("second commit: %s", code)
	}
	contents, code := store.DirectTxn().Contents(dest)
	if code != types.E_NONE || !slices.Equal(contents, []types.ObjID{second, first}) {
		t.Fatalf("destination contents = %v (%s), want [%d %d]", contents, code, second, first)
	}
}

func TestLoadedMoveValidatesDestinationChain(t *testing.T) {
	ctx, store := newMoveTestContext(t)
	first, second := createMoveTestObject(t, store), createMoveTestObject(t, store)
	dest := createMoveTestObject(t, store)
	if code := store.DirectTxn().MoveObject(dest, second, 0); code != types.E_NONE {
		t.Fatalf("setup move: %s", code)
	}
	outer := store.BeginSnapshot(0)
	defer outer.Release()
	ctx.StoreTxn = outer
	stageLoadedMove(t, ctx, first, dest, 0)
	inner := store.BeginSnapshot(0)
	defer inner.Release()
	ctx.StoreTxn = inner
	stageLoadedMove(t, ctx, second, first, 0)
	if code := inner.Commit(); code != types.E_NONE {
		t.Fatalf("first commit: %s", code)
	}
	if code := outer.Commit(); code != types.E_INVARG {
		t.Fatalf("stale ancestor commit = %s, want E_INVARG", code)
	}
	ctx.StoreTxn = store.BeginSnapshot(0)
	defer ctx.StoreTxn.Release()
	if _, code := ApplyMoveLifecycle(ctx, types.NewObj(first), types.NewObj(dest), 0); code != types.E_RECMOVE {
		t.Fatalf("serial move into descendant = %s, want E_RECMOVE", code)
	}
}

func BenchmarkLoadedMove(b *testing.B) {
	for _, n := range []int{0, 128, 1024, 8192} {
		for _, toRoom := range []bool{true, false} {
			b.Run(fmt.Sprintf("items=%d/toRoom=%t", n, toRoom), func(b *testing.B) {
				s := dbstore.NewStore()
				for id := 0; id < n+3; id++ {
					obj := dbstore.NewObjectBuilder(types.ObjID(id))
					obj.SetLocation(types.ObjNothing)
					switch id {
					case 0:
						obj.SetContents([]types.ObjID{2})
					case 2:
						obj.SetLocation(0)
						children := make([]types.ObjID, n)
						for i := range children {
							children[i] = types.ObjID(i + 3)
						}
						obj.SetContents(children)
					default:
						if id >= 3 {
							obj.SetLocation(2)
						}
					}
					if err := s.Add(obj.Build()); err != nil {
						b.Fatal(err)
					}
				}
				dest := types.ObjNothing
				if toRoom {
					dest = 1
				}
				ctx := newTestExecutionForSession(NewSession(NewRegistry(), NoHost()))
				ctx.Store = s
				b.ReportAllocs()
				for b.Loop() {
					tx := s.BeginSnapshot(0)
					ctx.StoreTxn = tx
					stageLoadedMove(b, ctx, 2, dest, 0)
					if got, code := tx.Location(2); got != dest || code != types.E_NONE {
						b.Fatalf("staged location = #%d (%s), want #%d", got, code, dest)
					}
					tx.Release()
				}
			})
		}
	}
}
