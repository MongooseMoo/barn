package store

import (
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestSnapshotLeavesDetachedWaifsMutable(t *testing.T) {
	s := oneBodyStore(t)
	for _, name := range []string{":n", ":self", ":alias"} {
		mustDefine(t, s.DirectTxn(), 0, name, 0)
	}
	w := types.NewWaif(0, 0).SetProperty("n", types.NewInt(1))
	w.SetProperty("self", w)
	if ec := s.DirectTxn().DefineProperty(0, "w", NewProperty(w, 0, PropRead, false, true)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	snapshot, rewrite := s.SnapshotWithRoots([]types.Value{w})
	w.SetProperty("n", types.NewInt(2))
	property, ok := snapshot.Objects[0].Property("w")
	if !ok || property.Value != rewrite.Rewrite(w) || !property.Value.Equal(w) {
		t.Fatal("numbered and external aliases lost their shared identity")
	}
	if n, ok := property.Value.GetProperty("n"); !ok || n != types.NewInt(1) {
		t.Fatalf("snapshot n = %v, want 1", n)
	}
	if self, ok := property.Value.GetProperty("self"); !ok || self != property.Value {
		t.Fatal("snapshot did not preserve the WAIF cycle")
	}
	additional := types.NewWaif(0, 0).SetProperty("alias", w)
	if alias, ok := rewrite.Rewrite(additional).GetProperty("alias"); !ok || alias != property.Value {
		t.Fatal("additional value lost its captured alias")
	}
}

func TestSnapshotCopiesForeignWaifsWithoutTakingOwnership(t *testing.T) {
	s, owner := oneBodyStore(t), NewStore()
	mustDefine(t, s.DirectTxn(), 0, ":n", 0)
	w := types.NewWaif(0, 0)
	mustSetWaif(t, owner.DirectTxn(), w, "n", 7)
	s.SetPendingFinalizations([]types.Value{w})
	snapshot := s.Snapshot()
	_, rewrite := s.SnapshotWithRoots([]types.Value{w})
	mustSetWaif(t, owner.DirectTxn(), w, "n", 8)
	waifNumber(t, owner.DirectTxn(), w, 8)
	if len(snapshot.PendingFinalizations) != 1 {
		t.Fatalf("pending = %v", snapshot.PendingFinalizations)
	}
	for _, frozen := range []types.Value{snapshot.PendingFinalizations[0], rewrite.Rewrite(w)} {
		if !frozen.Equal(w) {
			t.Fatal("snapshot changed the foreign WAIF identity")
		}
		if n, ok := frozen.GetProperty("n"); !ok || n != types.NewInt(7) {
			t.Fatalf("snapshot n = %v, want 7", n)
		}
	}
}

func TestLiveCheckpointStillRejectsForeignWaifs(t *testing.T) {
	s, owner := NewStore(), NewStore()
	w := types.NewWaif(0, 0)
	mustSetWaif(t, owner.DirectTxn(), w, "n", 7)
	capture := s.CaptureCheckpoint([]types.Value{w})
	defer capture.Close()
	if _, _, err := capture.MaterializeForSerialization(); err == nil || !strings.Contains(err.Error(), "no image at checkpoint timestamp") {
		t.Fatalf("live checkpoint of foreign WAIF returned %v", err)
	}
}
