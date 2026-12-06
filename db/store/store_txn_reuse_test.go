package store

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// spentSlice reads other.plain in a snapshot, commits it and releases it the
// way the runtime ends a slice.
func spentSlice(t *testing.T, s *Store, other types.ObjID) *StoreTxn {
	t.Helper()
	tx := s.BeginSnapshot(0)
	if _, ec := tx.FindProperty(other, "plain"); ec != types.E_NONE {
		t.Fatalf("read: %v", ec)
	}
	if ec := tx.Commit(); ec != types.E_NONE {
		t.Fatalf("commit: %v", ec)
	}
	tx.Release()
	return tx
}

// The next slice takes over the spent slice's maps emptied: nothing it read,
// cached or resolved carries over, and it reads the store afresh.
func TestBeginSnapshotAfterReusesEmptiedMaps(t *testing.T) {
	s, _, other := hotReadFixture(t)
	prev := spentSlice(t, s, other)
	if len(prev.propertyReads) == 0 || len(prev.objects) == 0 {
		t.Fatalf("the spent slice recorded no reads")
	}
	commitValue(t, s, other, "plain", types.NewInt(5))

	next := s.BeginSnapshotAfter(prev)
	defer next.Release()
	if next.propertyReads == nil || next.objects == nil {
		t.Fatalf("the next slice did not take over the spent slice's maps")
	}
	if len(next.propertyReads) != 0 || len(next.objects) != 0 {
		t.Fatalf("the next slice carried %d reads and %d images", len(next.propertyReads), len(next.objects))
	}
	if prev.propertyReads != nil || prev.objects != nil || prev.store != nil {
		t.Fatalf("the spent slice kept its maps")
	}
	view, ec := next.FindProperty(other, "plain")
	if ec != types.E_NONE || view.Value.Int() != 5 {
		t.Fatalf("plain = %v %v, want the committed 5", view.Value, ec)
	}
	if again := s.BeginSnapshotAfter(prev); again.propertyReads != nil {
		again.Release()
		t.Fatalf("a consumed transaction gave its maps twice")
	} else {
		again.Release()
	}
}

// A transaction not yet released keeps its maps.
func TestBeginSnapshotAfterLeavesALiveTransaction(t *testing.T) {
	s, _, other := hotReadFixture(t)
	prev := s.BeginSnapshot(0)
	defer prev.Release()
	if _, ec := prev.FindProperty(other, "plain"); ec != types.E_NONE {
		t.Fatalf("read: %v", ec)
	}
	next := s.BeginSnapshotAfter(prev)
	defer next.Release()
	if len(prev.propertyReads) == 0 || next.propertyReads != nil {
		t.Fatalf("maps moved from a transaction still in use")
	}
}
