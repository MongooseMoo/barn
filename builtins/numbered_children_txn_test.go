package builtins

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func TestChildrenValidatesNumberedMembership(t *testing.T) {
	for _, tc := range []struct {
		operation string
		anonymous bool
		fullRead  bool
	}{
		{"create", true, false},
		{"recycle", true, false},
		{"reparent", true, false},
		{"create", true, true},
		{"create", false, false},
		{"recycle", false, false},
		{"reparent", false, false},
		{"renumber", false, false},
	} {
		label := tc.operation
		if tc.anonymous {
			label += "-anonymous"
		}
		if tc.fullRead {
			label += "-full-read"
		}
		t.Run(label, func(t *testing.T) {
			s := dbstore.NewStore()
			for _, id := range []types.ObjID{0, 1} {
				if err := s.Add(dbstore.NewObject(id, 0)); err != nil {
					t.Fatal(err)
				}
			}
			live := s.DirectTxn()
			create := func(tx *dbstore.StoreTxn, parents []types.ObjID, anonymous bool) types.ObjID {
				t.Helper()
				id, ec := tx.CreateObject(parents, 0, anonymous)
				if ec != types.E_NONE {
					t.Fatal(ec)
				}
				return id
			}
			destination := types.ObjID(1)
			if tc.operation == "renumber" {
				destination = create(live, nil, false)
				if err := s.Recycle(destination); err != nil {
					t.Fatal(err)
				}
			}
			var child types.ObjID
			if tc.operation != "create" {
				child = create(live, []types.ObjID{0}, tc.anonymous)
			}

			ctx := newTestExecution()
			ctx.Store = s
			ctx.StoreTxn = s.BeginSnapshot(0)
			defer ctx.StoreTxn.Release()
			read := func() types.Value {
				t.Helper()
				res := admitTestBuiltin("children", ctx, []types.Value{types.NewObj(0)})
				if !res.IsNormal() {
					t.Fatalf("children(0): %+v", res)
				}
				return res.Val
			}
			before := read()
			if tc.fullRead {
				if _, ec := ctx.StoreTxn.AnonymousChildren(0); ec != types.E_NONE {
					t.Fatal(ec)
				}
			}
			if ec := ctx.StoreTxn.SetObjectName(1, "observed"); ec != types.E_NONE {
				t.Fatal(ec)
			}

			switch tc.operation {
			case "create":
				writer := s.BeginSnapshot(0)
				defer writer.Release()
				create(writer, []types.ObjID{0}, tc.anonymous)
				if ec := writer.Commit(); ec != types.E_NONE {
					t.Fatal(ec)
				}
			case "recycle":
				if err := s.Recycle(child); err != nil {
					t.Fatal(err)
				}
			case "reparent":
				if ec := s.ChangeParents(child, []types.ObjID{destination}); ec != types.E_NONE {
					t.Fatal(ec)
				}
			case "renumber":
				if err := s.Renumber(child, destination); err != nil {
					t.Fatal(err)
				}
			}
			if after := read(); !after.Equal(before) {
				t.Fatalf("snapshot children changed from %v to %v", before, after)
			}
			current, ec := live.Children(0)
			if ec != types.E_NONE {
				t.Fatal(ec)
			}
			same := before.Equal(types.NewList(objIDsToValues(current)))
			if same != tc.anonymous {
				t.Fatalf("snapshot children %v, current children %v", before, current)
			}
			ec = ctx.StoreTxn.Commit()
			if tc.anonymous && !tc.fullRead {
				if ec != types.E_NONE {
					t.Fatalf("anonymous-only change blocked numbered read: %v %+v", ec, ctx.StoreTxn.Conflicts())
				}
				return
			}
			want := dbstore.ConflictChildren
			if tc.fullRead {
				want = dbstore.ConflictRelationship
			}
			conflicts := ctx.StoreTxn.Conflicts()
			if ec != types.E_INVARG || len(conflicts) != 1 || conflicts[0].Kind != want || conflicts[0].ObjID != 0 {
				t.Fatalf("commit returned %v %+v; want one %s conflict on #0", ec, conflicts, want)
			}
		})
	}
}
