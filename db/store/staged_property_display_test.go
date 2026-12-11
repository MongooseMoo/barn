package store

import (
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestStagedPropertyWritePreservesDisplayName(t *testing.T) {
	owner, perms := types.ObjID(7), PropRead|PropWrite
	cases := []struct {
		name  string
		write func(*testing.T, *StoreTxn, types.ObjID)
		value int64
		owner types.ObjID
		perms PropertyPerms
	}{
		{
			name: "SetPropertyValue",
			write: func(t *testing.T, tx *StoreTxn, id types.ObjID) {
				if ec := tx.SetPropertyValue(id, "myprop", types.NewInt(2)); ec != types.E_NONE {
					t.Fatalf("SetPropertyValue: %v", ec)
				}
			},
			value: 2,
			perms: PropRead,
		},
		{
			name: "WriteLocalProperty",
			write: func(t *testing.T, tx *StoreTxn, id types.ObjID) {
				for _, value := range []int64{2, 3} {
					_, outcome, ec, err := tx.WriteLocalProperty(id, "MyProp", types.NewInt(value), func(PropertyView) error { return nil })
					if outcome != LocalWriteDone || ec != types.E_NONE || err != nil {
						t.Fatalf("WriteLocalProperty: outcome=%v code=%v err=%v", outcome, ec, err)
					}
				}
			},
			value: 3,
			perms: PropRead,
		},
		{
			name: "SetPropertyInfo",
			write: func(t *testing.T, tx *StoreTxn, id types.ObjID) {
				if ec := tx.SetPropertyInfo(id, "myprop", &owner, &perms); ec != types.E_NONE {
					t.Fatalf("SetPropertyInfo: %v", ec)
				}
			},
			value: 1,
			owner: owner,
			perms: perms,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, ids := immutFixture(t, 1)
			id := ids[0]
			tx := s.BeginSnapshot(0)
			defer tx.Release()
			if ec := tx.DefineProperty(id, "MyProp", NewProperty(types.NewInt(1), 0, PropRead, false, true)); ec != types.E_NONE {
				t.Fatalf("DefineProperty: %v", ec)
			}
			tc.write(t, tx, id)
			mustCommit(t, tx)

			published := s.DirectTxn()
			names, ec := published.DefinedPropertyNames(id)
			if ec != types.E_NONE || !slices.Equal(names, []string{"MyProp"}) {
				t.Errorf("published names = %q (%v), want [MyProp]", names, ec)
			}
			prop, ok, ec := published.LocalProperty(id, "MYPROP")
			if ec != types.E_NONE || !ok || !prop.Value.Identical(types.NewInt(tc.value)) || prop.Owner != tc.owner || prop.Perms != tc.perms {
				t.Errorf("published property = %+v (found=%v, code=%v), want value %d owner %d perms %v", prop, ok, ec, tc.value, tc.owner, tc.perms)
			}
		})
	}
}

func TestAlternatingStagedPropertyWritesAndRename(t *testing.T) {
	s, ids := immutFixture(t, 1)
	id := ids[0]
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	for _, name := range []string{"Alpha", "Bravo"} {
		if ec := tx.DefineProperty(id, name, NewProperty(types.NewInt(0), 0, PropRead, false, true)); ec != types.E_NONE {
			t.Fatal(ec)
		}
	}
	write := func(name string, previous, next int64) {
		t.Helper()
		old, outcome, ec, err := tx.WriteLocalProperty(id, name, types.NewInt(next), func(PropertyView) error { return nil })
		if outcome != LocalWriteDone || ec != types.E_NONE || err != nil || !old.Identical(types.NewInt(previous)) {
			t.Fatalf("write %s: old=%v outcome=%v code=%v err=%v", name, old, outcome, ec, err)
		}
	}
	write("Alpha", 0, 1)
	write("Bravo", 0, 2)
	if tx.cachedLocalProperty(id, "Alpha") == nil || tx.cachedLocalProperty(id, "Bravo") == nil {
		t.Fatal("alternating definitions did not retain both write entries")
	}
	write("Alpha", 1, 3)
	write("Bravo", 2, 4)
	if ec := tx.RenameProperty(id, "alpha", "Charlie"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if _, outcome, _, _ := tx.WriteLocalProperty(id, "Alpha", types.NewInt(9), func(PropertyView) error { return nil }); outcome != LocalWriteNotLocal {
		t.Fatalf("write to the old definition name had outcome %v", outcome)
	}
	write("Charlie", 3, 5)
	write("Bravo", 4, 6)
	mustCommit(t, tx)
	if names, ec := s.DirectTxn().DefinedPropertyNames(id); ec != types.E_NONE || !slices.Equal(names, []string{"Charlie", "Bravo"}) {
		t.Fatalf("published names = %v, code = %v", names, ec)
	}
	for name, want := range map[string]int64{"charlie": 5, "bravo": 6} {
		if value, ec := s.DirectTxn().PropertyValue(id, name); ec != types.E_NONE || !value.Identical(types.NewInt(want)) {
			t.Fatalf("published %s = %v, code = %v", name, value, ec)
		}
	}
}

func TestOwnedPropertyReadStillConflicts(t *testing.T) {
	s, ids := immutFixture(t, 1)
	id := ids[0]
	for _, name := range []string{"watched", "other"} {
		if ec := s.DirectTxn().DefineProperty(id, name, NewProperty(types.NewInt(0), 0, PropRead, false, true)); ec != types.E_NONE {
			t.Fatal(ec)
		}
	}
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	if ec := tx.SetPropertyValue(id, "other", types.NewInt(1)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if v, ec := tx.FindLiveProperty(id, "WATCHED"); ec != types.E_NONE || !v.Value.Identical(types.NewInt(0)) {
		t.Fatalf("read = %v, code = %v", v.Value, ec)
	}
	if ec := s.DirectTxn().SetPropertyValue(id, "watched", types.NewInt(2)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if v, ec := tx.FindLiveProperty(id, "WATCHED"); ec != types.E_NONE || !v.Value.Identical(types.NewInt(0)) {
		t.Fatalf("repeated snapshot read = %v, code = %v", v.Value, ec)
	}
	if ec := tx.Commit(); ec != types.E_INVARG || !tx.ValidationFailed() {
		t.Fatalf("commit = %v, validation failed = %v", ec, tx.ValidationFailed())
	}
}
