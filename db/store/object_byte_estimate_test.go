package store

import (
	"fmt"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestObjectByteEstimateTracksReadDependencies(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*Store) types.ErrorCode
		delta  int
	}{
		{"verb added", func(s *Store) types.ErrorCode {
			_, err := s.AddVerb(1, NewVerb([]string{"added", "alias"}, 0, VerbExecute, VerbArgs{}, nil))
			return err
		}, 32 + len("added alias") + 1},
		{"verb deleted", func(s *Store) types.ErrorCode {
			return s.DeleteVerb(1, "verb000")
		}, -(32 + len("verb000 alias000") + 1)},
		{"verb renamed", func(s *Store) types.ErrorCode {
			return s.SetVerbInfoByIndex(1, 0, 0, VerbExecute, []string{"renamed", "longer-alias"})
		}, len("renamed longer-alias") - len("verb000 alias000")},
		{"property value changed", func(s *Store) types.ErrorCode {
			return s.DirectTxn().SetPropertyValue(1, "prop000", types.NewStr("longer"))
		}, len("longer") - len("old")},
		{"property added", func(s *Store) types.ErrorCode {
			return s.DirectTxn().DefineProperty(1, "added", NewProperty(types.NewInt(1), 0, PropRead, false, true))
		}, 32 + len("added") + 1 + 24 + 16},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := objectEstimateStore(t, 1)
			direct := s.DirectTxn()
			stale := s.BeginSnapshot(0)
			defer stale.Release()
			before, err := stale.ObjectByteEstimate(1)
			if err != types.E_NONE {
				t.Fatal(err)
			}
			// A dependent write to a different object forces read validation.
			if err := stale.SetPropertyValue(2, "guard", types.NewInt(int64(before))); err != types.E_NONE {
				t.Fatal(err)
			}
			if err := test.change(s); err != types.E_NONE {
				t.Fatal(err)
			}
			fresh, err := direct.ObjectByteEstimate(1)
			if err != types.E_NONE || fresh-before != test.delta {
				t.Fatalf("estimate = %d (was %d), error %v, want delta %d", fresh, before, err, test.delta)
			}
			if err := stale.Commit(); err != types.E_INVARG || !stale.ValidationFailed() {
				t.Fatalf("commit after changing estimate = %v, want validation failure", err)
			}
		})
	}
}

func BenchmarkObjectByteEstimate(b *testing.B) {
	s := objectEstimateStore(b, 64)
	tx := s.DirectTxn()
	for b.Loop() {
		if _, err := tx.ObjectByteEstimate(1); err != types.E_NONE {
			b.Fatal(err)
		}
	}
}

func objectEstimateStore(t testing.TB, count int) *Store {
	t.Helper()
	store := NewStore()
	for _, id := range []types.ObjID{1, 2} {
		if err := store.Add(NewObject(id, 0)); err != nil {
			t.Fatal(err)
		}
	}
	direct := store.DirectTxn()
	if err := direct.DefineProperty(2, "guard", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); err != types.E_NONE {
		t.Fatal(err)
	}
	for i := range count {
		names := []string{fmt.Sprintf("verb%03d", i), fmt.Sprintf("alias%03d", i)}
		if _, err := store.AddVerb(1, NewVerb(names, 0, VerbExecute, VerbArgs{}, nil)); err != types.E_NONE {
			t.Fatal(err)
		}
		prop := NewProperty(types.NewStr("old"), 0, PropRead|PropWrite, false, true)
		if err := direct.DefineProperty(1, fmt.Sprintf("prop%03d", i), prop); err != types.E_NONE {
			t.Fatal(err)
		}
	}
	return store
}
