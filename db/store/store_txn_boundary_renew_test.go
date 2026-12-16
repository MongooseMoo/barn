package store

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestBoundaryRenewSkipsEmptyReadSets(t *testing.T) {
	store := newBoundaryRenewStore(t)
	tx := store.BeginSnapshot(0)
	defer tx.Release()
	// A previous slice may have passed along storage without any entries.
	tx.propertyReads.more = make(map[propertyReadKey]uint64)
	next, published, ec := tx.CommitAndRenewCarryingReads()
	defer next.Release()
	if ec != types.E_NONE || published || next == tx {
		t.Fatalf("empty boundary = %v, published = %v", ec, published)
	}
	if next.scalarReads.more != nil || next.relationshipReads.more != nil || next.propertyReads.more != nil ||
		next.propertyScans.more != nil || next.propertyShapeScans.more != nil || next.verbReads.more != nil || next.verbScans.more != nil {
		t.Fatal("empty boundary allocated read maps")
	}
}

func TestBoundaryRenewRebasesManyObjects(t *testing.T) {
	s := NewStore()
	const count = objIDSetLinearMax + 3
	for i := range count {
		id := types.ObjID(i)
		if err := s.Add(NewObject(id, 0)); err != nil {
			t.Fatal(err)
		}
		mustOK(t, s.DirectTxn().DefineProperty(id, "p", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)))
		addVerbT(t, s, id, []string{"look"}, VerbRead|VerbExecute)
	}
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	for i := range count {
		id := types.ObjID(i)
		_, ec := tx.PropertyValue(id, "p")
		mustOK(t, ec)
		if _, _, err := tx.FindVerb(id, "look"); err != nil {
			t.Fatal(err)
		}
		if i != 0 {
			mustOK(t, tx.SetPropertyValue(id, "p", types.NewInt(1)))
			mustOK(t, tx.SetVerbCode(id, "look", []string{"return 1;"}))
		}
	}
	next, published, ec := tx.CommitAndRenewCarryingReads()
	defer next.Release()
	if ec != types.E_NONE || !published || next.verbReads.len() != count || next.propertyReads.len() != count {
		t.Fatalf("renew = %v, published = %v, verbs = %d, properties = %d", ec, published, next.verbReads.len(), next.propertyReads.len())
	}
	mustOK(t, next.validateReads())
	mustOK(t, s.DirectTxn().SetVerbCode(1, "look", []string{"return 2;"}))
	if ec := next.validateReads(); ec != types.E_INVARG {
		t.Fatalf("carried verb failed to conflict: %v", ec)
	}
}

func TestBoundaryRenewPreservesResolutionDependencies(t *testing.T) {
	for _, kind := range []string{"property-shape", "verb-memo"} {
		t.Run(kind, func(t *testing.T) {
			s := newBoundaryRenewStore(t)
			tx := s.BeginSnapshot(0)
			if kind == "property-shape" {
				if _, ec := tx.PropertyValue(0, "missing"); ec != types.E_PROPNF {
					t.Fatalf("missing property: %v", ec)
				}
			} else {
				warm := s.BeginSnapshot(0)
				warm.findVerb(0, "missing", true)
				warm.Release()
				tx.findVerb(0, "missing", true)
				if !tx.usedVerbMemo {
					t.Fatal("expected memoized missing verb")
				}
			}
			if ec := tx.SetPropertyValue(0, "written", types.NewInt(5)); ec != types.E_NONE {
				t.Fatal(ec)
			}
			next, _, ec := tx.CommitAndRenewCarryingReads()
			if ec != types.E_NONE {
				t.Fatal(ec)
			}
			defer next.Release()
			if kind == "property-shape" {
				if ec := s.DirectTxn().DefineProperty(0, "missing", NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)); ec != types.E_NONE {
					t.Fatal(ec)
				}
			} else {
				addVerbT(t, s, 0, []string{"missing"}, VerbRead|VerbExecute)
			}
			if ec := next.SetPropertyValue(0, "later", types.NewInt(7)); ec != types.E_NONE {
				t.Fatal(ec)
			}
			if ec := next.Commit(); ec != types.E_INVARG || !next.ValidationFailed() {
				t.Fatalf("commit after changed resolution = %v, validation failure=%v", ec, next.ValidationFailed())
			}
		})
	}
}

func newBoundaryRenewStore(t *testing.T) *Store {
	t.Helper()
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	for _, name := range []string{"seen", "written", "later"} {
		if errCode := store.DirectTxn().DefineProperty(0, name, NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
			t.Fatalf("DefineProperty %s failed: %v", name, errCode)
		}
	}
	return store
}

// A stale read is reported even when nothing has been written yet: a plain
// CommitAndRenew would have skipped validation and silently dropped the read.
func TestCommitAndRenewCarryingReadsRejectsStaleReadWithoutWrites(t *testing.T) {
	store := newBoundaryRenewStore(t)
	tx := store.BeginSnapshot(0)
	defer tx.Release()
	if _, errCode := tx.PropertyValue(0, "seen"); errCode != types.E_NONE {
		t.Fatalf("PropertyValue failed: %v", errCode)
	}
	if errCode := store.DirectTxn().SetPropertyValue(0, "seen", types.NewInt(2)); errCode != types.E_NONE {
		t.Fatalf("live SetPropertyValue failed: %v", errCode)
	}

	next, published, errCode := tx.CommitAndRenewCarryingReads()
	if errCode != types.E_INVARG || published {
		t.Fatalf("renew over a stale read = (%v, published=%v), want E_INVARG without publishing", errCode, published)
	}
	if next != tx {
		t.Fatal("a failed renew must hand back the same transaction")
	}
	if !tx.ValidationFailed() {
		t.Fatal("a stale read at the boundary must count as a validation failure")
	}
}

// The boundary publishes the staged writes and hands back a transaction at the
// current clock. Reads on the object it republished are carried at the versions
// the publication gave them, so the renewed transaction neither conflicts with
// its own publication nor stops watching that object.
func TestCommitAndRenewCarryingReadsCarriesReadsAndPublishes(t *testing.T) {
	store := newBoundaryRenewStore(t)
	tx := store.BeginSnapshot(0)
	if _, errCode := tx.PropertyValue(0, "seen"); errCode != types.E_NONE {
		t.Fatalf("PropertyValue seen failed: %v", errCode)
	}
	if errCode := tx.SetPropertyValue(0, "written", types.NewInt(5)); errCode != types.E_NONE {
		t.Fatalf("staged SetPropertyValue failed: %v", errCode)
	}

	next, published, errCode := tx.CommitAndRenewCarryingReads()
	if errCode != types.E_NONE || !published {
		t.Fatalf("renew = (%v, published=%v), want E_NONE with the write published", errCode, published)
	}
	defer next.Release()
	if next == tx || next.ReadTimestamp() <= tx.ReadTimestamp() {
		t.Fatalf("renewed txn readTS %d must advance past %d on a fresh transaction", next.ReadTimestamp(), tx.ReadTimestamp())
	}
	live, errCode := store.DirectTxn().PropertyValue(0, "written")
	if errCode != types.E_NONE || live.Int() != 5 {
		t.Fatalf("published value = %v (%v), want 5", live, errCode)
	}

	// #0 is the object the boundary republished; the carried read of #0.seen must
	// not make the renewed transaction conflict with that publication.
	if errCode := next.SetPropertyValue(0, "later", types.NewInt(7)); errCode != types.E_NONE {
		t.Fatalf("SetPropertyValue on renewed txn failed: %v", errCode)
	}
	if errCode := next.Commit(); errCode != types.E_NONE {
		t.Fatalf("renewed txn commit = %v, want E_NONE", errCode)
	}
}

func TestCommitAndRenewCarryingReadsStillWatchesRepublishedObject(t *testing.T) {
	store := newBoundaryRenewStore(t)
	tx := store.BeginSnapshot(0)
	if _, errCode := tx.PropertyValue(0, "seen"); errCode != types.E_NONE {
		t.Fatalf("PropertyValue seen failed: %v", errCode)
	}
	if errCode := tx.SetPropertyValue(0, "written", types.NewInt(5)); errCode != types.E_NONE {
		t.Fatalf("staged SetPropertyValue failed: %v", errCode)
	}
	next, _, errCode := tx.CommitAndRenewCarryingReads()
	if errCode != types.E_NONE {
		t.Fatalf("renew = %v, want E_NONE", errCode)
	}
	defer next.Release()

	// A live mutation of the carried read on the republished object, after the
	// boundary, must still be detected by the renewed transaction's commit.
	if errCode := store.DirectTxn().SetPropertyValue(0, "seen", types.NewInt(2)); errCode != types.E_NONE {
		t.Fatalf("live SetPropertyValue seen failed: %v", errCode)
	}
	if errCode := next.SetPropertyValue(0, "later", types.NewInt(7)); errCode != types.E_NONE {
		t.Fatalf("SetPropertyValue later failed: %v", errCode)
	}
	if errCode := next.Commit(); errCode != types.E_INVARG || !next.ValidationFailed() {
		t.Fatalf("renewed txn commit = %v (validationFailed=%v), want E_INVARG conflict on the carried read", errCode, next.ValidationFailed())
	}
}

func TestCommitAndRenewCarryingReadsKeepsReadsOfUntouchedObjects(t *testing.T) {
	store := newBoundaryRenewStore(t)
	child, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject failed: %v", errCode)
	}
	if errCode := store.DirectTxn().DefineProperty(child, "other", NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty other failed: %v", errCode)
	}

	tx := store.BeginSnapshot(0)
	if _, errCode := tx.PropertyValue(child, "other"); errCode != types.E_NONE {
		t.Fatalf("PropertyValue other failed: %v", errCode)
	}
	if errCode := tx.SetPropertyValue(0, "written", types.NewInt(5)); errCode != types.E_NONE {
		t.Fatalf("staged SetPropertyValue failed: %v", errCode)
	}
	next, _, errCode := tx.CommitAndRenewCarryingReads()
	if errCode != types.E_NONE {
		t.Fatalf("renew = %v, want E_NONE", errCode)
	}
	defer next.Release()

	// A live mutation of the carried read after the boundary must still be
	// detected when the renewed transaction commits.
	if errCode := store.DirectTxn().SetPropertyValue(child, "other", types.NewInt(2)); errCode != types.E_NONE {
		t.Fatalf("live SetPropertyValue other failed: %v", errCode)
	}
	if errCode := next.SetPropertyValue(0, "later", types.NewInt(7)); errCode != types.E_NONE {
		t.Fatalf("SetPropertyValue later failed: %v", errCode)
	}
	if errCode := next.Commit(); errCode != types.E_INVARG || !next.ValidationFailed() {
		t.Fatalf("renewed txn commit = %v (validationFailed=%v), want E_INVARG conflict on the carried read", errCode, next.ValidationFailed())
	}
}
