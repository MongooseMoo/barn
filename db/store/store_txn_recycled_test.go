package store

import (
	"runtime"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func expectNextSlot(t *testing.T, tx *StoreTxn, start, want types.ObjID) {
	t.Helper()
	if id, ec := tx.NextRecycledID(start, true); ec != types.E_NONE || id != want {
		t.Fatalf("next(%d) = %d, %v, want %d", start, id, ec, want)
	}
}

func stageRecreation(t *testing.T, tx *StoreTxn, id types.ObjID) {
	t.Helper()
	if handled, ec := tx.RecreateNumberedObject(id, 0, 0, true); !handled || ec != types.E_NONE {
		t.Fatalf("recreate(%d): %v, %v", id, handled, ec)
	}
}

func TestRecycledSelectionRechecksWaifReservations(t *testing.T) {
	s := NewStore()
	if err := s.Add(NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	s.AddRecycledSlot(3)
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	expectNextSlot(t, tx, -1, 1)
	stageRecreation(t, tx, 1)
	w := types.NewWaif(2, 1)
	s.RegisterWaif(2, w)
	if ec := tx.Commit(); ec == types.E_NONE || !tx.ValidationFailed() || s.DirectTxn().Valid(1) {
		t.Fatalf("late WAIF owner reservation ignored: %v", ec)
	}
	expectNextSlot(t, s.DirectTxn(), -1, 3)
	if got, ec := s.DirectTxn().NextRecycledID(-1, false); ec != types.E_NONE || got != 1 {
		t.Fatalf("unprotected lookup: %v, %v", got, ec)
	}
	runtime.KeepAlive(w)
}

func TestRecycledSelectionSnapshotAndPublication(t *testing.T) {
	s := NewStore()
	for id := range 67 {
		if err := s.Add(NewObject(types.ObjID(id), 0)); err != nil {
			t.Fatal(err)
		}
	}
	s.AddRecycledSlot(68)
	if err := s.Recycle(65); err != nil {
		t.Fatal(err)
	}
	tx, older := s.BeginSnapshot(0), s.BeginSnapshot(0)
	defer tx.Release()
	defer older.Release()
	expectNextSlot(t, tx, -1, 65)
	stageRecreation(t, tx, 65)
	expectNextSlot(t, tx, 65, 67)
	stageRecreation(t, tx, 67)
	expectNextSlot(t, tx, 67, 68)
	if !tx.Valid(65) || !tx.Valid(67) || s.DirectTxn().Valid(65) || s.DirectTxn().Valid(67) {
		t.Fatal("recreated slots not private to the writer")
	}
	if ec := tx.Commit(); ec != types.E_NONE {
		t.Fatal(ec)
	}
	expectNextSlot(t, older, -1, 65)
	expectNextSlot(t, older, 66, 67)
	expectNextSlot(t, s.DirectTxn(), -1, 68)
	stageRecreation(t, older, 65)
	if ec := older.Commit(); ec == types.E_NONE || !older.ValidationFailed() {
		t.Fatalf("concurrent reuse did not cause a retry: %v", ec)
	}
}

func TestRecycledSelectionValidatesFirstHoleAndReset(t *testing.T) {
	for _, change := range []string{"earlier", "later", "reset"} {
		t.Run(change, func(t *testing.T) {
			s := NewStore()
			for _, id := range []types.ObjID{0, 1, 2, 4} {
				if err := s.Add(NewObject(id, 0)); err != nil {
					t.Fatal(err)
				}
			}
			tx := s.BeginSnapshot(0)
			defer tx.Release()
			expectNextSlot(t, tx, -1, 3)
			stageRecreation(t, tx, 3)
			id := types.ObjID(4)
			if change == "earlier" {
				id = 2
			}
			if err := s.Recycle(id); err != nil {
				t.Fatal(err)
			}
			if change == "reset" {
				s.ResetMaxObject()
			}
			ec := tx.Commit()
			if change == "later" {
				if ec != types.E_NONE {
					t.Fatalf("unrelated recycle: %v", ec)
				}
			} else if ec == types.E_NONE || !tx.ValidationFailed() || s.DirectTxn().Valid(3) {
				t.Fatalf("stale allocation published: %v", ec)
			}
		})
	}
}

func TestRecycledSelectionStagedTopology(t *testing.T) {
	s := NewStore()
	if err := s.Add(NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	expectNextSlot(t, tx, -1, types.ObjNothing)
	id, ec := tx.CreateObject(nil, 0)
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	expectNextSlot(t, tx, id, types.ObjNothing)
	if handled, ec := tx.RecycleObject(id); !handled || ec != types.E_NONE {
		t.Fatal(handled, ec)
	}
	expectNextSlot(t, tx, id, id)
	if ec := tx.Commit(); ec != types.E_NONE {
		t.Fatal(ec)
	}
	expectNextSlot(t, s.DirectTxn(), -1, id)
}
