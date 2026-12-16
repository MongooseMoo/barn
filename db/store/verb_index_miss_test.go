package store

import (
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestIndexedVerbMissRecordsScanWithoutOwningVerbs(t *testing.T) {
	for _, method := range []struct {
		name string
		call func(*StoreTxn, int) types.ErrorCode
	}{
		{"resolve", func(tx *StoreTxn, index int) types.ErrorCode {
			_, ec := tx.ResolveVerbByIndex(0, index)
			return ec
		}},
		{"set code", func(tx *StoreTxn, index int) types.ErrorCode {
			return tx.SetVerbCodeByIndex(0, index, []string{"return 2;"})
		}},
	} {
		t.Run(method.name, func(t *testing.T) {
			s := NewStore()
			for _, id := range []types.ObjID{0, 1} {
				if err := s.Add(NewObject(id, 0)); err != nil {
					t.Fatal(err)
				}
			}
			if _, ec := s.AddVerb(0, NewVerb([]string{"look"}, 0, VerbRead, VerbArgs{}, nil)); ec != types.E_NONE {
				t.Fatal(ec)
			}
			tx := s.BeginSnapshot(0)
			defer tx.Release()
			if ec := method.call(tx, -1); ec != types.E_RANGE {
				t.Fatalf("negative-index error = %v, want E_RANGE", ec)
			}
			if _, ok := tx.verbScans.get(0); ok {
				t.Error("negative index recorded a verb scan")
			}
			if ec := method.call(tx, 1); ec != types.E_RANGE {
				t.Fatalf("missing-index error = %v, want E_RANGE", ec)
			}
			if version, ok := tx.verbScans.get(0); !ok || version != tx.object(0).verbVersion {
				t.Error("missing index did not record the observed list version")
			}
			if tx.owned[0] != 0 {
				t.Error("rejected index privatized the object")
			}
			if ec := tx.SetObjectName(1, "second verb missing"); ec != types.E_NONE {
				t.Fatalf("stage name: %v", ec)
			}
			if _, ec := s.AddVerb(0, NewVerb([]string{"listen"}, 0, VerbRead, VerbArgs{}, nil)); ec != types.E_NONE {
				t.Fatalf("add second verb: %v", ec)
			}
			if ec := tx.Commit(); ec != types.E_INVARG {
				t.Fatalf("commit after extending the verb list = %v, want E_INVARG", ec)
			}
			conflicts := tx.Conflicts()
			if len(conflicts) != 1 || !slices.ContainsFunc(conflicts, func(c ReadConflict) bool {
				return c.Kind == ConflictVerbScan && c.ObjID == 0
			}) {
				t.Fatalf("commit conflicts = %v, want only a verb scan on #0", conflicts)
			}
			name, ec := s.DirectTxn().ObjectName(1)
			if ec != types.E_NONE || name == "second verb missing" {
				t.Fatalf("name after rejected commit = %q, %v", name, ec)
			}
		})
	}
}
