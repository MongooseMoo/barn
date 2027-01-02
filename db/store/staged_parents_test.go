package store

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// stagedParentsStore is #0 defining a, #1 under #0 defining b, #2 under #1,
// #3 under #0 defining c, and #4 under #0.
func stagedParentsStore(t *testing.T) *Store {
	t.Helper()
	s := NewStore()
	if err := s.Add(NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	d := s.DirectTxn()
	for _, parent := range []types.ObjID{0, 1, 0, 0} {
		if _, code := d.CreateObject([]types.ObjID{parent}, 0); code != types.E_NONE {
			t.Fatal(code)
		}
	}
	for id, name := range map[types.ObjID]string{0: "a", 1: "b", 3: "c"} {
		if code := defineStagedParentsProperty(d, id, name); code != types.E_NONE {
			t.Fatal(code)
		}
	}
	return s
}

func defineStagedParentsProperty(tx *StoreTxn, id types.ObjID, name string) types.ErrorCode {
	return tx.DefineProperty(id, name, NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true))
}

// One transaction stages chparent(#1, #3) while another commits. The staged
// change loses when the other changed what it was worked out from, and
// otherwise publishes what the two changes give one after the other.
func TestStagedParentChangeAgainstAnotherCommit(t *testing.T) {
	for _, test := range []struct {
		name  string
		other func(*StoreTxn) types.ErrorCode
		loses bool
	}{
		{"crossing change", func(tx *StoreTxn) types.ErrorCode { return tx.ChangeParents(3, []types.ObjID{1}, nil) }, true},
		{"same object", func(tx *StoreTxn) types.ErrorCode { return tx.ChangeParents(1, []types.ObjID{4}, nil) }, true},
		{"new parent moved", func(tx *StoreTxn) types.ErrorCode { return tx.ChangeParents(3, nil, nil) }, true},
		{"descendant moved", func(tx *StoreTxn) types.ErrorCode { return tx.ChangeParents(2, []types.ObjID{0}, nil) }, true},
		{"property defined above the new parent", func(tx *StoreTxn) types.ErrorCode { return defineStagedParentsProperty(tx, 0, "d") }, true},
		{"property defined on a descendant", func(tx *StoreTxn) types.ErrorCode { return defineStagedParentsProperty(tx, 2, "d") }, true},
		{"object created under a descendant", func(tx *StoreTxn) types.ErrorCode {
			_, code := tx.CreateObject([]types.ObjID{2}, 0)
			return code
		}, true},
		{"new parent recycled", func(tx *StoreTxn) types.ErrorCode { code := tx.RecycleObject(3, nil); return code }, true},
		{"value set on the object", func(tx *StoreTxn) types.ErrorCode { return tx.SetPropertyValue(1, "a", types.NewInt(9)) }, true},
		{"value set on a descendant", func(tx *StoreTxn) types.ErrorCode { return tx.SetPropertyValue(2, "b", types.NewInt(9)) }, true},
		// The new slots copy owners and permissions from the new parent, and a
		// create's dependency on its parent's slots covers their values too.
		{"value set on the new parent", func(tx *StoreTxn) types.ErrorCode { return tx.SetPropertyValue(3, "c", types.NewInt(9)) }, true},
		{"another child moved under the new parent", func(tx *StoreTxn) types.ErrorCode { return tx.ChangeParents(4, []types.ObjID{3}, nil) }, false},
		{"object created under the new parent", func(tx *StoreTxn) types.ErrorCode {
			_, code := tx.CreateObject([]types.ObjID{3}, 0)
			return code
		}, false},
		{"verb added to the object", func(tx *StoreTxn) types.ErrorCode {
			_, code := tx.AddVerb(1, historyVerb("v0"))
			return code
		}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, serial := stagedParentsStore(t), stagedParentsStore(t)
			change := func(tx *StoreTxn) types.ErrorCode { return tx.ChangeParents(1, []types.ObjID{3}, nil) }
			run := func(on *Store, edit func(*StoreTxn) types.ErrorCode) {
				t.Helper()
				tx := on.BeginSnapshot(0)
				defer tx.Release()
				if code := edit(tx); code != types.E_NONE {
					t.Fatal(code)
				}
				if code := tx.Commit(); code != types.E_NONE {
					t.Fatal(code)
				}
			}
			tx := s.BeginSnapshot(0)
			defer tx.Release()
			if code := change(tx); code != types.E_NONE {
				t.Fatal(code)
			}
			run(s, test.other)
			run(serial, test.other)
			code := tx.Commit()
			if lost := code != types.E_NONE; lost != test.loses {
				t.Fatalf("commit = %s, want it to lose: %v", code, test.loses)
			}
			if !test.loses {
				run(serial, change)
			}
			if diff := dumpHistory(s.DirectTxn(), 6).diff(dumpHistory(serial.DirectTxn(), 6)); diff != "" {
				t.Fatalf("published state differs from the changes made in turn: %s", diff)
			}
		})
	}
}

// A transaction that looked up a verb or property through an object loses to a
// commit that changed the object's parents.
func TestInheritedReadsLoseToParentChange(t *testing.T) {
	for name, read := range map[string]func(*StoreTxn){
		"missing verb":     func(tx *StoreTxn) { _, _, _ = tx.FindVerb(2, "v0") },
		"missing property": func(tx *StoreTxn) { _, _ = tx.FindProperty(2, "c") },
		"ancestry":         func(tx *StoreTxn) { tx.HasAncestor(2, 3) },
	} {
		t.Run(name, func(t *testing.T) {
			s := stagedParentsStore(t)
			if _, code := s.AddVerb(3, historyVerb("v0")); code != types.E_NONE {
				t.Fatal(code)
			}
			reader, mover := s.BeginSnapshot(0), s.BeginSnapshot(0)
			defer reader.Release()
			defer mover.Release()
			read(reader)
			if code := reader.SetPropertyValue(4, "a", types.NewInt(2)); code != types.E_NONE {
				t.Fatal(code)
			}
			if code := mover.ChangeParents(1, []types.ObjID{3}, nil); code != types.E_NONE {
				t.Fatal(code)
			}
			if code := mover.Commit(); code != types.E_NONE {
				t.Fatal(code)
			}
			if code := reader.Commit(); code == types.E_NONE {
				t.Fatal("the reader committed on an answer the parent change made stale")
			}
		})
	}
}

// #2 inherits #0.a through #1 and through #4. Two transactions that each cut one
// of the routes each leave the slot in place, so only one may commit.
func TestParentChangesCuttingBothRoutesConflict(t *testing.T) {
	s := stagedParentsStore(t)
	if code := s.ChangeParents(2, []types.ObjID{1, 4}); code != types.E_NONE {
		t.Fatal(code)
	}
	first, second := s.BeginSnapshot(0), s.BeginSnapshot(0)
	defer first.Release()
	defer second.Release()
	if code := first.ChangeParents(1, nil, nil); code != types.E_NONE {
		t.Fatal(code)
	}
	if code := second.ChangeParents(4, nil, nil); code != types.E_NONE {
		t.Fatal(code)
	}
	if code := first.Commit(); code != types.E_NONE {
		t.Fatal(code)
	}
	if code := second.Commit(); code == types.E_NONE {
		t.Fatalf("both committed; #2 slots = %v", s.load(2).properties)
	}
}

// A property defined after the move may take the name of a slot the object lost.
// A task that read the lost slot sees that it changed.
func TestDefinePropertyOverSlotLostToParentChange(t *testing.T) {
	s := stagedParentsStore(t)
	reader, mover := s.BeginSnapshot(0), s.BeginSnapshot(0)
	defer reader.Release()
	defer mover.Release()
	if code := reader.SetPropertyValue(4, "a", types.NewInt(2)); code != types.E_NONE {
		t.Fatal(code)
	}
	slot, _ := reader.object(1).properties.lookup("a")
	reader.markPropertyReadKey(1, "a", slot)
	if code := mover.ChangeParents(1, nil, nil); code != types.E_NONE {
		t.Fatal(code)
	}
	if code := defineStagedParentsProperty(mover, 1, "a"); code != types.E_NONE {
		t.Fatal(code)
	}
	if code := mover.Commit(); code != types.E_NONE {
		t.Fatalf("commit = %s with no other commit", code)
	}
	for _, id := range []types.ObjID{1, 2} {
		if prop, code := s.DirectTxn().FindProperty(id, "a"); code != types.E_NONE || prop.Value.Int() != 1 {
			t.Fatalf("#%d.a = %+v, %v", id, prop, code)
		}
	}
	if code := reader.Commit(); code == types.E_NONE {
		t.Fatal("a reader of the lost slot committed")
	}
}

// The slots a parent change publishes carry its commit's version or the one they
// had, a value it drops leaves the reference index, and the transaction that
// takes over after a boundary does not write through the published tables.
func TestStagedParentChangePublishesRebuiltSlots(t *testing.T) {
	s := stagedParentsStore(t)
	held, code := s.DirectTxn().CreateObject([]types.ObjID{0}, 0, true)
	if code != types.E_NONE {
		t.Fatal(code)
	}
	d := s.DirectTxn()
	for name, value := range map[string]types.Value{"a": types.NewAnon(held), "b": types.NewInt(7)} {
		if code := d.SetPropertyValue(2, name, value); code != types.E_NONE {
			t.Fatal(code)
		}
	}
	before, _ := s.load(2).properties.lookup("b")
	if holders := s.directRefs.snapshot(); len(holders) != 1 || holders[0].id != 2 {
		t.Fatalf("reference holders = %+v, want #2", holders)
	}
	tx := s.BeginSnapshot(0)
	// #1 and #2 lose a, and with #2's slot its anonymous object.
	if code := tx.ChangeParents(1, nil, nil); code != types.E_NONE {
		t.Fatal(code)
	}
	// #3 keeps a, now inherited another way, so a reader of that slot must lose.
	if code := tx.ChangeParents(3, []types.ObjID{4}, nil); code != types.E_NONE {
		t.Fatal(code)
	}
	next, _, code := tx.CommitAndRenew()
	if code != types.E_NONE {
		t.Fatal(code)
	}
	defer next.Release()
	if holders := s.directRefs.snapshot(); len(holders) != 0 {
		t.Fatalf("reference holders = %+v, want none", holders)
	}
	clock := s.clock.Load()
	if slot, ok := s.load(3).properties.lookup("a"); !ok || slot.version != clock {
		t.Fatalf("#3.a = %+v, want version %d", slot, clock)
	}
	for _, id := range []types.ObjID{1, 2, 3} {
		for name, slot := range s.load(id).properties.all() {
			if slot.version > clock {
				t.Errorf("#%d.%s has version %d past the clock %d", id, name, slot.version, clock)
			}
		}
	}
	if slot, _ := s.load(2).properties.lookup("b"); slot != before {
		t.Fatalf("#2.b = %+v, was %+v", slot, before)
	}
	if code := next.SetPropertyValue(2, "b", types.NewInt(8)); code != types.E_NONE {
		t.Fatal(code)
	}
	if slot, _ := s.load(2).properties.lookup("b"); slot != before {
		t.Fatalf("an uncommitted write shows in the live object: %+v", slot)
	}
}

// A staged parent change reaches the live store only through a commit that
// checks its reads, never through the flush a coarse builtin makes.
func TestStagedParentChangeRefusesUncheckedFlush(t *testing.T) {
	s := stagedParentsStore(t)
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	if code := tx.ChangeParents(1, []types.ObjID{3}, nil); code != types.E_NONE {
		t.Fatal(code)
	}
	if !tx.HasStagedTopology() || !tx.HasStagedVerbShape() {
		t.Fatal("a staged parent change does not ask a coarse builtin to commit it first")
	}
	if code := tx.FlushStagedToLive(); code == types.E_NONE {
		t.Fatal("the flush published a staged parent change")
	}
	if parents, _ := s.DirectTxn().Parents(1); len(parents) != 1 || parents[0] != 0 {
		t.Fatalf("live parents = %v, want [#0]", parents)
	}
}
