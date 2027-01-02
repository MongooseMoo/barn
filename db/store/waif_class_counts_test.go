package store

import (
	"maps"
	"runtime"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestVisitWaifCountsByClassMatchesWaifCountByClass(t *testing.T) {
	s := NewStore()
	live := []types.Value{
		types.NewWaif(57, 0), types.NewWaif(57, 0), types.NewWaif(61, 0),
		// 73 shares 57's shard.
		types.NewWaif(73, 0),
	}
	for _, w := range live {
		s.RegisterWaif(w.Class(), w)
	}
	got := map[types.ObjID]int{}
	s.visitWaifCountsByClass(func(types.Value) bool { return false }, func(class types.ObjID, n int) {
		if _, seen := got[class]; seen {
			t.Fatalf("class %d visited twice", class)
		}
		got[class] = n
	})
	want := s.WaifCountByClass()
	if !maps.Equal(got, want) || got[57] != 2 || got[61] != 1 || got[73] != 1 {
		t.Fatalf("visitWaifCountsByClass = %v, WaifCountByClass = %v", got, want)
	}
	runtime.KeepAlive(live)
}

// Toast moves a waif to #-1's count when an access finds its class recycled
// (waif.cc invalidate_waif), not before.
func TestWaifOfARecycledClassCountsUnderNothingOnceAccessed(t *testing.T) {
	s := NewStore()
	if err := s.Add(NewObject(57, 0)); err != nil {
		t.Fatal(err)
	}
	read, unread := types.NewWaif(57, 0), types.NewWaif(57, 0)
	s.RegisterWaif(57, read)
	s.RegisterWaif(57, unread)
	if err := s.DirectTxn().RecycleLiveObject(57); err != nil {
		t.Fatal(err)
	}
	check := func(tx *StoreTxn, want map[types.ObjID]int) {
		t.Helper()
		got := map[types.ObjID]int{}
		tx.VisitWaifCountsByClass(func(class types.ObjID, n int) { got[class] += n })
		if !maps.Equal(got, want) {
			t.Fatalf("counts = %v, want %v", got, want)
		}
	}
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	check(tx, map[types.ObjID]int{57: 2})
	if _, ec := tx.SyncWaifProperties(read); ec != types.E_NONE {
		t.Fatal(ec)
	}
	check(tx, map[types.ObjID]int{57: 1, types.ObjNothing: 1})
	check(s.DirectTxn(), map[types.ObjID]int{57: 2})
	mustOK(t, tx.Commit())
	check(s.DirectTxn(), map[types.ObjID]int{57: 1, types.ObjNothing: 1})
	runtime.KeepAlive([]types.Value{read, unread})
}
