//go:build elle

package store

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/types"
)

func TestSnapshotWithRootsReleasesGateBeforeObjectWalk(t *testing.T) {
	s := oneBodyStore(t)
	d := s.DirectTxn()
	mustDefine(t, d, 0, "base", 1)
	id := mustCreate(t, d, 0, false)
	mustDefine(t, d, id, "local", 2)
	class := mustCreate(t, d, 0, false)
	mustDefine(t, d, class, ":n", 0)
	mustDefine(t, d, class, ":child", 0)
	owner := NewStore()
	foreign := types.NewWaif(class, 0)
	mustSetWaif(t, owner.DirectTxn(), foreign, "n", 5)
	detached := types.NewWaif(class, 0).SetProperty("child", foreign)
	if ec := d.DefineProperty(id, "graph", NewProperty(detached, 0, PropRead, false, true)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	anon := mustCreate(t, d, id, true)
	mustSet(t, d, anon, "base", 3)
	w := types.NewWaif(class, 0).SetProperty("n", types.NewInt(4))
	pending := types.NewWaif(class, 0)
	s.SetPendingFinalizations([]types.Value{w, pending})
	roots := []types.Value{w, types.NewAnon(anon)}

	committed := false
	isolationprobe.SetPause(func(point string, _ []string) {
		if point != "checkpoint/object-captured/0" {
			return
		}
		// The next numbered object, anonymous roots and WAIF have yet to
		// be materialized. A writer must already be able to publish.
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		grant, err := s.AcquireExclusive(ctx)
		if err != nil {
			t.Fatalf("exclusive gate still held during object walk: %v", err)
		}
		grant.Release()
		detached.SetProperty("child", types.NewInt(15))
		mustSetWaif(t, owner.DirectTxn(), foreign, "n", 16)
		tx := s.BeginSnapshot(0)
		defer tx.Release()
		mustSet(t, tx, id, "local", 12)
		mustSet(t, tx, anon, "base", 13)
		if ec := tx.SetWaifProperty(w, "n", types.NewInt(14)); ec != types.E_NONE {
			t.Fatal(ec)
		}
		if ec := tx.Commit(); ec != types.E_NONE {
			t.Fatal(ec)
		}
		s.SetPendingFinalizations(nil)
		clear(roots)
		committed = true
	})
	defer isolationprobe.SetPause(nil)
	snapshot, rewrite := s.SnapshotWithRoots(roots)
	if !committed {
		t.Fatal("SnapshotWithRoots did not reach the checkpoint object walk")
	}
	if got := snapshot.PropertyNames[id]; !slices.Equal(got, []string{"local", "graph", "base"}) {
		t.Fatalf("property order = %v", got)
	}
	graph, ok := snapshot.Objects[id].Property("graph")
	if !ok || graph.Value.Type() != types.TYPE_WAIF {
		t.Fatal("missing WAIF graph")
	}
	child, ok := graph.Value.GetProperty("child")
	if !ok || !child.Equal(foreign) {
		t.Fatal("detached WAIF changed after capture")
	}
	if n, ok := child.GetProperty("n"); !ok || n != types.NewInt(5) {
		t.Fatalf("foreign WAIF n = %v, want 5", n)
	}
	if prop, ok := snapshot.Objects[id].Property("local"); !ok || prop.Value != types.NewInt(2) {
		t.Fatalf("numbered property = %v, want 2", prop.Value)
	}
	serial := rewrite.Rewrite(types.NewAnon(anon)).ID()
	if serial != snapshot.MaxObject+1 || len(snapshot.AnonymousObjects) != 1 || snapshot.AnonymousObjects[0].ID != serial {
		t.Fatalf("anonymous id = %d, max = %d, objects = %v", serial, snapshot.MaxObject, snapshot.AnonymousObjects)
	}
	if prop, ok := snapshot.AnonymousObjects[0].Property("base"); !ok || prop.Value != types.NewInt(3) {
		t.Fatalf("anonymous property = %v, want 3", prop.Value)
	}
	if got, ok := rewrite.Rewrite(w).GetProperty("n"); !ok || got != types.NewInt(4) {
		t.Fatalf("WAIF n = %v, want 4", got)
	}
	if got := snapshot.PendingFinalizations; len(got) != 1 || !got[0].Equal(pending) {
		t.Fatalf("pending roots = %v", got)
	}
	if len(s.waifs.history) != 0 {
		t.Fatal("snapshot retained WAIF history after materialization")
	}
}
