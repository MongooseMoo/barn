package store

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestChparentDescendantConflictTracksCreatedSubtree(t *testing.T) {
	for _, change := range []string{"definition", "relationship"} {
		t.Run(change, func(t *testing.T) {
			s := NewStore()
			if err := s.Add(NewObject(0, 0)); err != nil {
				t.Fatal(err)
			}
			direct := s.DirectTxn()
			child, ec := direct.CreateObject([]types.ObjID{0}, 0)
			if ec != types.E_NONE {
				t.Fatal(ec)
			}
			tx := s.BeginSnapshot(0)
			defer tx.Release()
			names := map[string]bool{"p": true}
			check := func(want bool) {
				t.Helper()
				if conflict, ec := tx.HasChparentDescendantPropertyConflict(0, names); conflict != want || ec != types.E_NONE {
					t.Fatalf("snapshot conflict=%v error=%v, want conflict=%v", conflict, ec, want)
				}
			}
			check(false)
			target := child
			kind := ConflictPropertyShape
			if change == "relationship" {
				target, ec = direct.CreateObject([]types.ObjID{child}, 0)
				if ec != types.E_NONE {
					t.Fatal(ec)
				}
				kind = ConflictRelationship
			}
			if ec := direct.DefineProperty(target, "p", NewProperty(types.NewInt(1), 0, PropRead, false, true)); ec != types.E_NONE {
				t.Fatal(ec)
			}
			check(false)
			if conflict, ec := direct.HasChparentDescendantPropertyConflict(0, names); !conflict || ec != types.E_NONE {
				t.Fatalf("live conflict=%v error=%v, want a definition conflict", conflict, ec)
			}
			if ec := tx.SetObjectName(0, "staged"); ec != types.E_NONE {
				t.Fatal(ec)
			}
			if ec := tx.Commit(); ec == types.E_NONE || !hasConflict(tx.Conflicts(), kind, child, "") {
				t.Fatalf("commit=%v conflicts=%v, want %v on #%d", ec, tx.Conflicts(), kind, child)
			}
		})
	}
}

func TestChparentDescendantConflictChecksDirectAnonymousDefinitions(t *testing.T) {
	s := NewStore()
	if err := s.Add(NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	direct := s.DirectTxn()
	child, ec := direct.CreateObject([]types.ObjID{0}, 0, true)
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	// The Store API can represent a local anonymous definition, while
	// MOO add_property() refuses this receiver type.
	if ec := direct.DefineProperty(child, "p", NewProperty(types.NewInt(1), 0, PropRead, false, true)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	if conflict, ec := tx.HasChparentDescendantPropertyConflict(0, map[string]bool{"p": true}); !conflict || ec != types.E_NONE {
		t.Fatalf("conflict=%v error=%v, want anonymous definition conflict", conflict, ec)
	}
}
