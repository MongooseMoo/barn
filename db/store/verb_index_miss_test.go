package store

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestIndexedVerbMissRecordsScanWithoutOwningVerbs(t *testing.T) {
	s := NewStore()
	if err := s.Add(NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	if _, ec := s.AddVerb(0, NewVerb([]string{"look"}, 0, VerbRead, VerbArgs{}, nil)); ec != types.E_NONE {
		t.Fatal(ec)
	}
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
			tx := s.BeginSnapshot(0)
			defer tx.Release()
			if ec := method.call(tx, -1); ec != types.E_RANGE {
				t.Fatalf("negative-index error = %v, want E_RANGE", ec)
			}
			if _, ok := tx.verbScans[0]; ok {
				t.Error("negative index recorded a verb scan")
			}
			if ec := method.call(tx, 1); ec != types.E_RANGE {
				t.Fatalf("missing-index error = %v, want E_RANGE", ec)
			}
			if version, ok := tx.verbScans[0]; !ok || version != tx.object(0).verbVersion {
				t.Error("missing index did not record the observed list version")
			}
			if tx.owned[0] != 0 {
				t.Error("rejected index privatized the object")
			}
		})
	}
}
