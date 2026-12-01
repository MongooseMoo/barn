package store

import (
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
			if len(s.ids.recycled) != 0 {
				t.Fatalf("reset retained trailing recycled IDs: %v", s.ids.recycled)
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
			if len(s.ids.recycled) != 1 || s.ids.recycled[0] != lower {
				t.Fatalf("reset lost the interior recycled ID: %v", s.ids.recycled)
			}
			if got := s.LowestFreeID(); got != lower || direct.Valid(got) {
				t.Fatalf("LowestFreeID = #%d, want genuinely free interior slot #%d", got, lower)
			}
		})
	}
}
