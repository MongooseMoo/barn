package store

import (
	"strconv"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/types"
)

func TestPinnedHistorySkipsUnproductiveFloorScan(t *testing.T) {
	s := oneBodyStore(t)
	d := s.DirectTxn()
	requireNone(t, "initial name", d.SetObjectName(0, "initial"))
	reader := s.BeginSnapshot(0)
	defer reader.Release()
	requireNone(t, "first write", d.SetObjectName(0, "middle"))
	writer := s.BeginSnapshot(0)
	defer writer.Release()
	requireNone(t, "second write", writer.SetObjectName(0, "latest"))

	// The oldest reader still needs the first version and no reader
	// census is due. Commit can leave both old versions in place.
	s.readers.floorMu.Lock()
	done := make(chan types.ErrorCode, 1)
	go func() { done <- writer.Commit() }()
	select {
	case ec := <-done:
		s.readers.floorMu.Unlock()
		requireNone(t, "commit", ec)
	case <-time.After(5 * time.Second):
		s.readers.floorMu.Unlock()
		<-done
		t.Fatal("commit waited for the floor gate with history pinned")
	}
	if got, ec := reader.ObjectName(0); ec != types.E_NONE || got != "initial" {
		t.Fatalf("pinned snapshot got %q (%v), want initial", got, ec)
	}
	writer.Release()
	reader.Release()
	if n := s.historyLen(0); n != 0 {
		t.Fatalf("retained %d versions after release", n)
	}
}

func TestMixedCommitRetainsUnchangedHolders(t *testing.T) {
	s := oneBodyStore(t)
	d := s.DirectTxn()
	a := mustCreate(t, d, 0, false)
	b := mustCreate(t, d, 0, false)
	stable := types.NewWaif(0, 0)
	changed := types.NewWaif(0, 0)
	mustDefine(t, d, a, "ref", 0)
	mustDefine(t, d, b, "ref", 0)
	mustDefine(t, d, b, "counter", 0)
	requireNone(t, "initial reference", d.SetPropertyValue(b, "ref", stable))
	requireRoots(t, s, stable)
	before := s.directRefs.snapshot()[0].refs
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	requireNone(t, "new reference", tx.SetPropertyValue(a, "ref", changed))
	mustSet(t, tx, b, "counter", 1)
	requireNone(t, "commit", tx.Commit())
	requireRoots(t, s, stable, changed)
	holders := s.directRefs.snapshot()
	if len(holders) != 2 || holders[1].id != b || &holders[1].refs[0] != &before[0] {
		t.Error("integer write rebuilt the untouched reference list")
	}
	// A scalar write can also invalidate the entire holder.
	requireNone(t, "invalidate", d.SetObjectFlag(b, FlagInvalid, true))
	requireRoots(t, s, changed)
}

func TestLiveInheritanceRefreshesOnlyRemovedReferences(t *testing.T) {
	s := oneBodyStore(t)
	d := s.DirectTxn()
	mustDefine(t, d, 0, "slot", 0)
	a := mustCreate(t, d, 0, false)
	b := mustCreate(t, d, 0, false)
	mustDefine(t, d, b, "other", 0)
	stable := types.NewWaif(0, 0)
	removed := types.NewWaif(0, 0)
	requireNone(t, "override", d.SetPropertyValue(a, "slot", removed))
	requireNone(t, "other", d.SetPropertyValue(b, "other", stable))
	requireRoots(t, s, stable, removed)
	before := s.directRefs.snapshot()[1].refs
	requireNone(t, "delete inherited slot", d.DeleteDefinedProperty(0, "slot"))
	requireRoots(t, s, stable)
	holders := s.directRefs.snapshot()
	if len(holders) != 1 || holders[0].id != b || &holders[0].refs[0] != &before[0] {
		t.Error("removing a clear slot rebuilt the untouched reference list")
	}
}

func BenchmarkMixedHolderCommit(b *testing.B) {
	s := NewStore()
	for id := range types.ObjID(16) {
		obj := NewObjectBuilder(id)
		for i := range 256 {
			obj.SetProperty("p"+strconv.Itoa(i), NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true))
		}
		if err := s.Add(obj.Build()); err != nil {
			b.Fatal(err)
		}
	}
	refs := [2]types.Value{types.NewWaif(0, 0), types.NewWaif(0, 0)}
	i := 0
	for b.Loop() {
		tx := s.BeginSnapshot(0)
		if ec := tx.SetPropertyValue(0, "p0", refs[i]); ec != types.E_NONE {
			b.Fatal(ec)
		}
		for id := types.ObjID(1); id < 16; id++ {
			if ec := tx.SetObjectName(id, "updated"); ec != types.E_NONE {
				b.Fatal(ec)
			}
		}
		if ec := tx.Commit(); ec != types.E_NONE {
			b.Fatal(ec)
		}
		tx.Release()
		i = 1 - i
	}
}
