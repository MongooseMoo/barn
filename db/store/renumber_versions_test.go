package store

import (
	"context"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// renumberUnderGate runs Store.Renumber the way the renumber() builtin does,
// under the exclusive commit gate, while other transactions stay open.
func renumberUnderGate(t *testing.T, s *Store, oldID, newID types.ObjID) {
	t.Helper()
	grant, err := s.AcquireExclusive(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer grant.Release()
	if err := s.Renumber(oldID, newID); err != nil {
		t.Fatalf("Renumber(#%d, #%d): %v", oldID, newID, err)
	}
}

// hasConflict reports whether conflicts holds a stale read of kind on objID
// (and, for a property, on name).
func hasConflict(conflicts []ReadConflict, kind ConflictKind, objID types.ObjID, name string) bool {
	for _, c := range conflicts {
		if c.Kind == kind && c.ObjID == objID && (name == "" || c.Name == name) {
			return true
		}
	}
	return false
}

func TestRenumberOwnerAdoptionKeepsStaleSlotDependencies(t *testing.T) {
	for _, changed := range []string{"p", "other"} {
		t.Run(changed, func(t *testing.T) {
			s := NewStore()
			for _, id := range []types.ObjID{1, 2, 3} {
				if err := s.Add(NewObject(id, 1)); err != nil {
					t.Fatal(err)
				}
			}
			d := s.DirectTxn()
			for _, name := range []string{"p", "other"} {
				owner := types.ObjID(1)
				if name == "p" {
					owner = 3
				}
				if ec := d.DefineProperty(2, name, NewProperty(types.NewInt(0), owner, PropRead, false, true)); ec != types.E_NONE {
					t.Fatal(ec)
				}
			}
			tx := s.BeginSnapshot(0)
			defer tx.Release()
			if _, ok, ec := tx.LocalProperty(2, changed); !ok || ec != types.E_NONE {
				t.Fatalf("read #2.%s: %v", changed, ec)
			}
			if ec := d.SetPropertyValue(2, changed, types.NewInt(1)); ec != types.E_NONE {
				t.Fatal(ec)
			}
			tx.PrepareLiveMutation()
			if err := tx.RenumberLiveObject(3, 0); err != nil {
				t.Fatal(err)
			}
			tx.MarkLiveMutated()
			if p, ok, ec := tx.LocalProperty(2, "p"); !ok || ec != types.E_NONE || p.Owner != 0 {
				t.Fatalf("same-slice #2.p: %+v, found=%v, error=%v", p, ok, ec)
			}
			if p, ok, ec := tx.LocalProperty(2, changed); !ok || ec != types.E_NONE || p.Value.Int() != 0 {
				t.Fatalf("snapshot #2.%s: %+v, found=%v, error=%v", changed, p, ok, ec)
			}
			if ec := tx.SetObjectName(1, "private"); ec != types.E_NONE {
				t.Fatal(ec)
			}
			if ec := tx.Commit(); ec == types.E_NONE || !hasConflict(tx.Conflicts(), ConflictProperty, 2, changed) {
				t.Fatalf("commit = %v, conflicts = %+v; want stale #2.%s", ec, tx.Conflicts(), changed)
			}
		})
	}
}

func TestRenumberMovesAndRewritesStagedPropertyDefinitions(t *testing.T) {
	s := NewStore()
	for _, id := range []types.ObjID{1, 2} {
		if err := s.Add(NewObject(id, 1)); err != nil {
			t.Fatal(err)
		}
	}
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	for id, owner := range map[types.ObjID]types.ObjID{1: 0, 2: 2} {
		if ec := tx.DefineProperty(id, "staged", NewProperty(types.NewInt(12), owner, PropRead, false, true)); ec != types.E_NONE {
			t.Fatal(ec)
		}
	}
	// The builtin flushes definitions before renumber. Exercise the Store
	// method's existing ability to move a definition still in its write set.
	if err := tx.RenumberLiveObject(2, 0); err != nil {
		t.Fatal(err)
	}
	tx.MoveStagedObjectWrites(2, 0)
	tx.ForgetObject(2)
	if ec := tx.AdoptLiveObject(0); ec != types.E_NONE {
		t.Fatal(ec)
	}
	tx.ApplyStagedObjectWrites(0)
	for id, owner := range map[types.ObjID]types.ObjID{1: types.ObjNothing, 0: 0} {
		p, ok, ec := tx.LocalProperty(id, "staged")
		if !ok || ec != types.E_NONE || p.Owner != owner || p.Value.Int() != 12 {
			t.Errorf("#%d.staged: %+v, found=%v, error=%v; want owner #%d and value 12", id, p, ok, ec, owner)
		}
		write := tx.staged.propertyDefines[propertyWriteKey{objID: id, name: "staged"}]
		if write.prop.owner != owner {
			t.Errorf("#%d.staged write owner = #%d; want #%d", id, write.prop.owner, owner)
		}
	}
}

func TestRenumberOwnerAdoptionCarriesKeyedDependency(t *testing.T) {
	for _, stale := range []bool{false, true} {
		t.Run(map[bool]string{false: "current", true: "stale"}[stale], func(t *testing.T) {
			s := mapKeyStore(t, kv("a", 1))
			const moving, destination types.ObjID = 2, 1
			if err := s.Add(NewObject(moving, moving)); err != nil {
				t.Fatal(err)
			}
			owner := moving
			d := s.DirectTxn()
			if ec := d.SetPropertyInfo(0, "m", &owner, nil); ec != types.E_NONE {
				t.Fatal(ec)
			}
			tx := s.BeginSnapshot(0)
			defer tx.Release()
			if v, ok := keyedRead(t, tx, "a"); !ok || v.Int() != 1 || len(tx.mapKeys) != 1 {
				t.Fatalf("keyed read = %v, found=%v, marked slots=%d", v, ok, len(tx.mapKeys))
			}
			if stale {
				if ec := d.SetPropertyValue(0, "m", types.NewMap([][2]types.Value{kv("a", 2)})); ec != types.E_NONE {
					t.Fatal(ec)
				}
			}
			if err := tx.RenumberLiveObject(moving, destination); err != nil {
				t.Fatal(err)
			}
			tx.MarkLiveMutated()
			if ec := tx.SetObjectName(0, "private"); ec != types.E_NONE {
				t.Fatal(ec)
			}
			if stale {
				mustLose(t, tx, ConflictProperty)
			} else {
				mustCommit(t, tx)
			}
		})
	}
}

// TestRenumberPropertyOwnerFixInvalidatesConcurrentSlotRead is the history
// FuzzStoreCommitsMatchSerialReplay found (rapid seed 6666356451387711135):
// #0 is recycled, a transaction sets an inherited slot owned by #0, renumber(#3)
// takes the freed #0 and clears every owner equal to #0 to #-1 (Toast
// db_renumber_object), and then the transaction commits. Serially the renumber
// comes first or the commit fails, so the slot must end owned by #-1. The
// transaction's staged slot carries the owner it read (#0); it must fail
// validation instead of writing that back. The property is defined by #1, not
// by the recycled #0, so the slot survives the recycle as it does in Toast.
func TestRenumberPropertyOwnerFixInvalidatesConcurrentSlotRead(t *testing.T) {
	s := NewStore()
	if err := s.Add(NewObject(0, types.ObjNothing)); err != nil {
		t.Fatal(err)
	}
	d := s.DirectTxn()
	for _, parent := range []types.ObjID{0, 1, 0} {
		if _, ec := d.CreateObject([]types.ObjID{parent}, types.ObjNothing); ec != types.E_NONE {
			t.Fatalf("create under #%d: %s", parent, ec)
		}
	}
	// #1 defines a owned by #0, so #2's inherited slot of a is owned by #0.
	if ec := d.DefineProperty(1, "a", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); ec != types.E_NONE {
		t.Fatalf("define #1.a: %s", ec)
	}
	if err := s.Recycle(0); err != nil {
		t.Fatal(err)
	}

	tx := s.BeginSnapshot(0)
	if ec := tx.SetPropertyValue(2, "a", types.NewInt(0)); ec != types.E_NONE {
		t.Fatalf("set #2.a: %s", ec)
	}
	renumberUnderGate(t, s, 3, 0)

	next, _, ec := tx.CommitAndRenewCarryingReads()
	if ec == types.E_NONE {
		next.Release()
		t.Errorf("commit after renumber rewrote #2.a's owner validated; it read the slot before the rewrite")
	} else {
		if !hasConflict(tx.Conflicts(), ConflictProperty, 2, "a") {
			t.Errorf("conflicts = %+v, want a stale read of #2.a", tx.Conflicts())
		}
		tx.Release()
	}

	// The slot itself: with the commit refused it is still #2's clear
	// inherited slot.
	prop, ok, ec := s.DirectTxn().LocalProperty(2, "a")
	if ec != types.E_NONE || !ok {
		t.Fatalf("find #2.a: ok=%v %s", ok, ec)
	}
	if !prop.Clear {
		t.Errorf("#2.a = %v, want the clear inherited slot the refused commit left", prop.Value)
	}
	if prop.Owner != types.ObjNothing {
		t.Errorf("#2.a owner = #%d, want #-1 (renumber cleared the owner equal to the new id)", prop.Owner)
	}
}

// TestRenumberVerbOwnerFixInvalidatesConcurrentVerbRead checks that renumber's
// rewrite of a verbdef owner gives that verb a new version, as an ordinary
// committed write of the verb does, so a transaction's read of the verb is
// stale at validation.
func TestRenumberVerbOwnerFixInvalidatesConcurrentVerbRead(t *testing.T) {
	s := NewStore()
	for id := types.ObjID(0); id <= 2; id++ {
		if err := s.Add(NewObject(id, 0)); err != nil {
			t.Fatal(err)
		}
	}
	if _, ec := s.AddVerb(0, NewVerb([]string{"greet"}, 2, VerbRead|VerbExecute, VerbArgs{This: "this", Prep: "none", That: "none"}, []string{"return 0;"})); ec != types.E_NONE {
		t.Fatalf("add verb: %s", ec)
	}
	if ec := s.DirectTxn().DefineProperty(1, "x", NewProperty(types.NewInt(0), 1, PropRead|PropWrite, false, true)); ec != types.E_NONE {
		t.Fatalf("define #1.x: %s", ec)
	}

	tx := s.BeginSnapshot(0)
	defer tx.Release()
	verb, err := tx.FindVerbOnObject(0, "greet")
	if err != nil {
		t.Fatal(err)
	}
	if verb.Owner != 2 {
		t.Fatalf("verb owner before renumber = #%d, want #2", verb.Owner)
	}
	if ec := tx.SetPropertyValue(1, "x", types.NewInt(1)); ec != types.E_NONE {
		t.Fatalf("set #1.x: %s", ec)
	}
	renumberUnderGate(t, s, 2, 3)

	if ec := tx.Commit(); ec == types.E_NONE {
		t.Fatalf("commit validated after renumber rewrote the owner of a verb it read")
	}
	if !hasConflict(tx.Conflicts(), ConflictVerb, 0, "") {
		t.Errorf("conflicts = %+v, want a stale read of the verb #0:greet", tx.Conflicts())
	}
}

// TestRenumberAnonymousRewritesInvalidateConcurrentReads checks that the
// rewrites renumber makes on an anonymous object (its parent, its owner and its
// slot owners) move the versions a transaction's reads of them recorded.
func TestRenumberAnonymousRewritesInvalidateConcurrentReads(t *testing.T) {
	cases := []struct {
		name string
		kind ConflictKind
		prop string
		read func(tx *StoreTxn, anon types.ObjID) types.ErrorCode
	}{
		{"parents", ConflictRelationship, "", func(tx *StoreTxn, anon types.ObjID) types.ErrorCode {
			_, ec := tx.Parents(anon)
			return ec
		}},
		{"owner", ConflictScalar, "", func(tx *StoreTxn, anon types.ObjID) types.ErrorCode {
			_, ec := tx.ObjectOwner(anon)
			return ec
		}},
		{"property owner", ConflictProperty, "p", func(tx *StoreTxn, anon types.ObjID) types.ErrorCode {
			_, ec := tx.FindProperty(anon, "p")
			return ec
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := NewStore()
			for id := types.ObjID(0); id <= 2; id++ {
				if err := s.Add(NewObject(id, 0)); err != nil {
					t.Fatal(err)
				}
			}
			// #2 is the free id renumber(#1) moves to; the anonymous object
			// takes a fresh id above it.
			if err := s.Recycle(2); err != nil {
				t.Fatal(err)
			}
			d := s.DirectTxn()
			// #1 defines p owned by #1; the anonymous child is owned by #1.
			if ec := d.DefineProperty(1, "p", NewProperty(types.NewInt(0), 1, PropRead|PropWrite, false, true)); ec != types.E_NONE {
				t.Fatalf("define #1.p: %s", ec)
			}
			anon, ec := d.CreateObject([]types.ObjID{1}, 1, true)
			if ec != types.E_NONE {
				t.Fatalf("create anonymous child: %s", ec)
			}
			if ec := d.DefineProperty(0, "x", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); ec != types.E_NONE {
				t.Fatalf("define #0.x: %s", ec)
			}

			tx := s.BeginSnapshot(0)
			defer tx.Release()
			if ec := tc.read(tx, anon); ec != types.E_NONE {
				t.Fatalf("read: %s", ec)
			}
			if ec := tx.SetPropertyValue(0, "x", types.NewInt(1)); ec != types.E_NONE {
				t.Fatalf("set #0.x: %s", ec)
			}
			renumberUnderGate(t, s, 1, 2)

			if ec := tx.Commit(); ec == types.E_NONE {
				t.Fatalf("commit validated after renumber rewrote the anonymous object's %s", tc.name)
			}
			if !hasConflict(tx.Conflicts(), tc.kind, anon, tc.prop) {
				t.Errorf("conflicts = %+v, want a stale %s read of the anonymous object", tx.Conflicts(), tc.name)
			}
		})
	}
}
