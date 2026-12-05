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
