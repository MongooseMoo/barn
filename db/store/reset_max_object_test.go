package store

import (
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestResetMaxObjectKeepsRecycledIDsConsistent(t *testing.T) {
	for _, recycleInTransaction := range []bool{false, true} {
		name := "direct recycle"
		if recycleInTransaction {
			name = "committed recycle"
		}
		t.Run(name, func(t *testing.T) {
			s := NewStore()
			if err := s.Add(NewObject(0, 0)); err != nil {
				t.Fatal(err)
			}
			direct := s.DirectTxn()
			create := func(tx *StoreTxn) types.ObjID {
				t.Helper()
				id, ec := tx.CreateObject([]types.ObjID{types.ObjNothing}, 0)
				if ec != types.E_NONE {
					t.Fatalf("create object: %v", ec)
				}
				return id
			}
			lower, highest := create(direct), create(direct)
			if recycleInTransaction {
				tx := s.BeginSnapshot(0)
				defer tx.Release()
				if handled, ec := tx.RecycleObject(highest); !handled || ec != types.E_NONE {
					t.Fatalf("stage recycle: handled=%v, error=%v", handled, ec)
				}
				if ec := tx.Commit(); ec != types.E_NONE {
					t.Fatalf("commit recycle: %v", ec)
				}
			} else if err := s.Recycle(highest); err != nil {
				t.Fatal(err)
			}
			s.ResetMaxObject()
			if got := direct.MaxObject(); got != lower {
				t.Fatalf("reset max = #%d, want #%d", got, lower)
			}
			recycled := func() (ids []types.ObjID) {
				s.VisitRecycledObjects(0, func(id types.ObjID) bool {
					ids = append(ids, id)
					return true
				})
				return ids
			}
			if got := recycled(); len(got) != 0 {
				t.Fatalf("reset retained trailing recycled IDs: %v", got)
			}
			if got := create(direct); got != highest || !direct.Valid(got) {
				t.Fatalf("direct create = #%d, want reused live #%d", got, highest)
			}
			if got := s.LowestFreeID(); got != highest+1 {
				t.Errorf("LowestFreeID = #%d, want #%d after replacement", got, highest+1)
			}
			tx := s.BeginSnapshot(0)
			defer tx.Release()
			if got := create(tx); got != highest+1 {
				t.Fatalf("staged create = #%d, want #%d", got, highest+1)
			}
			if ec := tx.Commit(); ec != types.E_NONE {
				t.Fatalf("commit create: %v", ec)
			}
			if err := s.Recycle(lower); err != nil {
				t.Fatal(err)
			}
			s.ResetMaxObject()
			if got := recycled(); !slices.Equal(got, []types.ObjID{lower}) {
				t.Fatalf("reset lost the interior recycled ID: %v", got)
			}
			if got := s.LowestFreeID(); got != lower || direct.Valid(got) {
				t.Fatalf("LowestFreeID = #%d, want genuinely free interior slot #%d", got, lower)
			}
		})
	}
}

func TestResetMaxObjectReusePreservesSnapshotIncarnations(t *testing.T) {
	s := NewStore()
	if err := s.Add(NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	direct := s.DirectTxn()
	id := createObjectForResetTest(t, direct)
	if ec := direct.SetObjectName(id, "old"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	before := s.BeginSnapshot(0)
	defer before.Release()
	if err := s.Recycle(id); err != nil {
		t.Fatal(err)
	}
	between := s.BeginSnapshot(0)
	defer between.Release()
	observedVacancy := s.BeginSnapshot(0)
	defer observedVacancy.Release()
	if observedVacancy.Valid(id) {
		t.Fatal("recycled slot still valid")
	}
	s.ResetMaxObject()
	creator := s.BeginSnapshot(0)
	defer creator.Release()
	if got := createObjectForResetTest(t, creator); got != id {
		t.Fatalf("staged create reused #%d, want #%d", got, id)
	}
	if direct.Valid(id) || !creator.Valid(id) {
		t.Fatal("staged create changed the live slot or is absent from its own transaction")
	}
	if ec := creator.SetObjectName(id, "new"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	mustCommit(t, creator)
	after := s.BeginSnapshot(0)
	defer after.Release()

	for name, tx := range map[string]*StoreTxn{"old": before, "new": after} {
		if got, ec := tx.ObjectName(id); got != name || ec != types.E_NONE {
			t.Errorf("snapshot name = %q, %v, want %q", got, ec, name)
		}
	}
	// This transaction first looks the id up after replacement, so it
	// requires the actual intermediate tombstone in history.
	if between.Valid(id) {
		t.Error("snapshot taken between recycle and replacement resurrected the old incarnation")
	}
	if ec := observedVacancy.SetObjectName(0, "dependent"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	mustLose(t, observedVacancy, ConflictScalar)
}

func TestResetMaxObjectStagedCreatorsCannotReplaceEachOthersIncarnations(t *testing.T) {
	for _, change := range []string{"live", "recycled"} {
		t.Run(change, func(t *testing.T) {
			s := NewStore()
			if err := s.Add(NewObject(0, 0)); err != nil {
				t.Fatal(err)
			}
			id := createObjectForResetTest(t, s.DirectTxn())
			if err := s.Recycle(id); err != nil {
				t.Fatal(err)
			}
			s.ResetMaxObject()
			first := s.BeginSnapshot(0)
			defer first.Release()
			if got := createObjectForResetTest(t, first); got != id {
				t.Fatalf("first reservation = #%d, want #%d", got, id)
			}
			s.ResetMaxObject()
			second := s.BeginSnapshot(0)
			defer second.Release()
			if got := createObjectForResetTest(t, second); got != id {
				t.Fatalf("second reservation = #%d, want #%d", got, id)
			}
			mustCommit(t, second)
			if change == "recycled" {
				if err := s.Recycle(id); err != nil {
					t.Fatal(err)
				}
			}
			mustLose(t, first, ConflictObjectID)
			if s.DirectTxn().Valid(id) != (change == "live") {
				t.Fatal("rejected publication changed the winning slot")
			}
		})
	}
}

func TestCreateRepublishesItsAllocationHighWaterAfterReset(t *testing.T) {
	s := NewStore()
	if err := s.Add(NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	id := createObjectForResetTest(t, tx)
	s.ResetMaxObject()
	mustCommit(t, tx)
	if next := createObjectForResetTest(t, s.DirectTxn()); next != id+1 {
		t.Fatalf("direct create reused #%d, want #%d", next, id+1)
	}
}

func TestResetMaxObjectReuseConflictsWithAnOlderLiveSnapshot(t *testing.T) {
	s := NewStore()
	if err := s.Add(NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	id := createObjectForResetTest(t, s.DirectTxn())
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	if !tx.Valid(id) {
		t.Fatal("older transaction did not see the original object")
	}
	if err := s.Recycle(id); err != nil {
		t.Fatal(err)
	}
	s.ResetMaxObject()
	if got := createObjectForResetTest(t, tx); got != id {
		t.Fatalf("staged allocation = #%d, want #%d", got, id)
	}
	mustLose(t, tx, ConflictObjectID)
	if s.DirectTxn().Valid(id) {
		t.Fatal("older transaction replaced a tombstone outside its snapshot")
	}
}

func createObjectForResetTest(t *testing.T, tx *StoreTxn) types.ObjID {
	t.Helper()
	id, ec := tx.CreateObject(nil, 0)
	if ec != types.E_NONE {
		t.Fatalf("create: %v", ec)
	}
	return id
}
