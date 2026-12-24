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
	if prev.propertyReads.len() == 0 || prev.objects.len() == 0 {
		t.Fatalf("the spent slice recorded no reads")
	}
	commitValue(t, s, other, "plain", types.NewInt(5))

	next := s.BeginSnapshotAfter(prev)
	defer next.ReturnSliceSnapshot()
	if next.propertyReads.more == nil || next.objects.more == nil {
		t.Fatalf("the next slice did not take over the spent slice's maps")
	}
	if next.propertyReads.len() != 0 || next.objects.len() != 0 {
		t.Fatalf("the next slice carried %d reads and %d images", next.propertyReads.len(), next.objects.len())
	}
	if prev.propertyReads.more != nil || prev.objects.more != nil || prev.store != nil {
		t.Fatalf("the spent slice kept its maps")
	}
	view, ec := next.FindProperty(other, "plain")
	if ec != types.E_NONE || view.Value.Int() != 5 {
		t.Fatalf("plain = %v %v, want the committed 5", view.Value, ec)
	}
	again := s.BeginSnapshotAfter(prev)
	defer again.ReturnSliceSnapshot()
	if again.propertyReads.more != nil || again.propertyReads.wide != nil {
		t.Fatalf("a consumed transaction gave its maps twice")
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
	defer next.ReturnSliceSnapshot()
	if prev.propertyReads.len() == 0 || next.propertyReads.more != nil || next.propertyReads.wide != nil {
		t.Fatalf("maps moved from a transaction still in use")
	}
}

func TestBeginSnapshotAfterKeepsEmptyVerbResolveStorage(t *testing.T) {
	s := siteWorld(t)
	prev := s.BeginSnapshot(0)
	defer prev.Release()
	if _, _, err := prev.findVerb(2, "look", true); err != nil {
		t.Fatal(err)
	}
	if len(prev.verbResolve) == 0 {
		t.Fatal("the original lookup filed no resolution")
	}
	mustOK(t, prev.SetObjectName(3, "changed"))
	mustCommit(t, prev)
	prev.Release()
	if prev.verbResolve == nil || len(prev.verbResolve) != 0 {
		t.Fatal("commit did not keep the empty resolution map")
	}
	_, definer, err := s.DirectTxn().findVerb(2, "look", true)
	if err != nil {
		t.Fatal(err)
	}
	mustOK(t, s.DirectTxn().SetVerbCode(definer, "look", []string{"return 42;"}))
	next := s.BeginSnapshotAfter(prev)
	defer next.ReturnSliceSnapshot()
	if prev.verbResolve != nil || next.verbResolve == nil || len(next.verbResolve) != 0 {
		t.Fatal("the next slice did not take the empty resolution map")
	}
	verb, _, err := next.findVerb(2, "look", true)
	if err != nil || verb == nil || len(verb.code) != 1 || verb.code[0] != "return 42;" {
		t.Fatalf("the next slice did not see current code: %v", err)
	}
}
