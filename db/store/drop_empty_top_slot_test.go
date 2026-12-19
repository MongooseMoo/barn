package store

import "testing"

// Toast's db_set_last_used_objid(last) after an anonymous or failed create
// lowers the highest number by one slot only, and only when it is empty.
func TestDropEmptyTopSlotLowersOneRecycledSlot(t *testing.T) {
	s := NewStore()
	if err := s.Add(NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	direct := s.DirectTxn()
	live := createObjectForResetTest(t, direct)
	lower := createObjectForResetTest(t, direct)
	top := createObjectForResetTest(t, direct)

	if direct.DropEmptyTopSlot() || direct.MaxObject() != top {
		t.Fatalf("live top #%d dropped: max #%d", top, direct.MaxObject())
	}
	if err := s.Recycle(lower); err != nil {
		t.Fatal(err)
	}
	if err := s.Recycle(top); err != nil {
		t.Fatal(err)
	}
	if !direct.DropEmptyTopSlot() || direct.MaxObject() != lower {
		t.Fatalf("max after drop = #%d, want #%d", direct.MaxObject(), lower)
	}
	tx := s.BeginSnapshot(0)
	if got := createObjectForResetTest(t, tx); got != top {
		t.Fatalf("create after drop = #%d, want #%d", got, top)
	}
	mustCommit(t, tx)
	tx.Release()
	if !direct.Valid(top) || direct.MaxObject() != top {
		t.Fatalf("reused #%d valid=%v, max #%d", top, direct.Valid(top), direct.MaxObject())
	}
	if live >= lower {
		t.Fatalf("unexpected numbering: #%d, #%d", live, lower)
	}
}

func TestDropEmptyTopSlotKeepsUncommittedAllocation(t *testing.T) {
	s := NewStore()
	if err := s.Add(NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	direct := s.DirectTxn()
	top := createObjectForResetTest(t, direct)
	if err := s.Recycle(top); err != nil {
		t.Fatal(err)
	}
	pending := s.BeginSnapshot(0)
	defer pending.Release()
	staged := createObjectForResetTest(t, pending)
	if direct.DropEmptyTopSlot() {
		t.Fatalf("dropped the top slot while #%d is allocated but uncommitted", staged)
	}
	mustCommit(t, pending)
	if direct.MaxObject() != staged {
		t.Fatalf("max = #%d, want #%d", direct.MaxObject(), staged)
	}
}
