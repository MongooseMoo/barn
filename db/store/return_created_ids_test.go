package store

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func returnedIDsStore(t *testing.T) *Store {
	t.Helper()
	s := NewStore()
	if err := s.Add(NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	return s
}

func stageCreate(t *testing.T, s *Store, want types.ObjID) *StoreTxn {
	t.Helper()
	tx := s.BeginSnapshot(0)
	id, code := tx.CreateObject([]types.ObjID{0}, 0)
	if code != types.E_NONE || id != want {
		t.Fatalf("create = #%d %v, want #%d", id, code, want)
	}
	return tx
}

func abandonCreate(tx *StoreTxn) {
	tx.ReturnCreatedIDs()
	tx.Release()
}

func TestAbandonedCreateReturnsItsNumber(t *testing.T) {
	s := returnedIDsStore(t)
	abandonCreate(stageCreate(t, s, 1))
	abandonCreate(stageCreate(t, s, 1))
	tx := stageCreate(t, s, 1)
	if code := tx.Commit(); code != types.E_NONE {
		t.Fatal(code)
	}
	abandonCreate(tx) // Published, so the number stays taken.
	abandonCreate(stageCreate(t, s, 2))
}

// Two overlapping creates give both numbers back in either order.
func TestOverlappingAbandonedCreatesReturnBothNumbers(t *testing.T) {
	for _, firstLast := range []bool{false, true} {
		s := returnedIDsStore(t)
		a, b := stageCreate(t, s, 1), stageCreate(t, s, 2)
		if firstLast {
			a, b = b, a
		}
		abandonCreate(a)
		abandonCreate(b)
		abandonCreate(stageCreate(t, s, 1))
	}
}

// A published later number keeps the next create above it.
func TestAbandonedCreateBelowPublishedNumberStaysAGap(t *testing.T) {
	s := returnedIDsStore(t)
	a, b := stageCreate(t, s, 1), stageCreate(t, s, 2)
	abandonCreate(a)
	if code := b.Commit(); code != types.E_NONE {
		t.Fatal(code)
	}
	abandonCreate(b)
	abandonCreate(stageCreate(t, s, 3))
	if len(s.ids.returned) != 0 {
		t.Fatalf("kept %v, which no create can be given", s.ids.returned)
	}
}

// After reset_max_object() two creates can hold one number. The one that lost
// it to a published object must not give it back.
func TestAbandonedCreateKeepsAnotherTransactionsNumber(t *testing.T) {
	s := returnedIDsStore(t)
	a := stageCreate(t, s, 1)
	s.ResetMaxObject()
	b := stageCreate(t, s, 1)
	if code := b.Commit(); code != types.E_NONE {
		t.Fatal(code)
	}
	b.Release()
	abandonCreate(a)
	abandonCreate(stageCreate(t, s, 2))
}
