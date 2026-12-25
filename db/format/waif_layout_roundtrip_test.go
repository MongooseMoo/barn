package format

import (
	"testing"

	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// A class property deleted and added again drops a WAIF's own value whether the
// database was saved and loaded before both steps or between them.
func TestWaifPropertyAddedAgainAcrossReload(t *testing.T) {
	first, second := ":first", ":second"
	define := func(s *store.Store, name string, value int64) {
		t.Helper()
		prop := store.NewProperty(types.NewInt(value), 0, store.PropRead|store.PropWrite, false, true)
		if ec := s.DirectTxn().DefineProperty(0, name, prop); ec != types.E_NONE {
			t.Fatal(ec)
		}
	}
	remove := func(s *store.Store) {
		t.Helper()
		if ec := s.DirectTxn().DeleteDefinedProperty(0, first); ec != types.E_NONE {
			t.Fatal(ec)
		}
	}
	reload := func(s *store.Store) *store.Store {
		t.Helper()
		loaded, err := dumpAndReload(s)
		if err != nil {
			t.Fatal(err)
		}
		return loaded
	}
	for _, tc := range []struct {
		name string
		run  func(*store.Store) *store.Store
	}{
		{"before", func(s *store.Store) *store.Store {
			s = reload(s)
			// The loaded class holds its own strings; add the property back
			// under the one it was loaded with, so only the order changes.
			names, ec := s.DirectTxn().DefinedPropertyNames(0)
			if ec != types.E_NONE || names[0] != first {
				t.Fatalf("loaded names %v, %v", names, ec)
			}
			remove(s)
			define(s, names[0], 7)
			return s
		}},
		{"between", func(s *store.Store) *store.Store {
			remove(s)
			s = reload(s)
			define(s, first, 7)
			return s
		}},
		{"after", func(s *store.Store) *store.Store {
			remove(s)
			define(s, first, 7)
			return reload(s)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := store.NewStore()
			if err := s.Add(store.NewObject(0, 0)); err != nil {
				t.Fatal(err)
			}
			define(s, first, 1)
			define(s, second, 2)
			w := types.NewWaif(0, 0)
			s.RegisterWaif(0, w)
			for name, value := range map[string]int64{"first": 10, "second": 20} {
				if ec := s.DirectTxn().SetWaifProperty(w, name, types.NewInt(value)); ec != types.E_NONE {
					t.Fatal(ec)
				}
			}
			holder := store.NewProperty(w, 0, store.PropRead, false, true)
			if ec := s.DirectTxn().DefineProperty(0, "holder", holder); ec != types.E_NONE {
				t.Fatal(ec)
			}
			s = tc.run(s)
			held, ec := s.DirectTxn().FindProperty(0, "holder")
			if ec != types.E_NONE {
				t.Fatal(ec)
			}
			tx := s.BeginSnapshot(0)
			defer tx.Release()
			for name, want := range map[string]int64{first: 7, second: 20} {
				_, prop, syncErr, ec := tx.FindWaifClassProperty(held.Value, name, true)
				if syncErr != types.E_NONE || ec != types.E_NONE || prop.Value != types.NewInt(want) {
					t.Errorf("%s = %v (%v, %v), want %d", name, prop.Value, syncErr, ec, want)
				}
			}
		})
	}
}
