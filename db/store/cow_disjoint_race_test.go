package store

import (
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/types"
)

func TestCOWRoomValueAcrossMove(t *testing.T) {
	for _, readRoom := range []bool{false, true} {
		s, ids := setupMoveContentsBatch(t, 4096)
		mustDefine(t, s.DirectTxn(), 0, "n", 0)
		old, value, move := s.BeginSliceSnapshot(true), s.BeginSliceSnapshot(false), s.BeginSliceSnapshot(false)
		if readRoom {
			_, ec := value.Contents(0)
			requireNone(t, "read room", ec)
		}
		mustSet(t, value, 0, "n", 1)
		requireNone(t, "move", move.MoveObject(4096, 0, 1))
		requireNone(t, "publish move", move.Commit())
		move.ReturnSliceSnapshot()
		want := int64(1)
		if ec := value.Commit(); readRoom {
			if ec != types.E_INVARG || !value.ValidationFailed() {
				t.Fatalf("published after stale contents: %v", ec)
			}
			want = 0
		} else {
			requireNone(t, "merge room value", ec)
		}
		value.ReturnSliceSnapshot()
		got, ec := old.Contents(0)
		requireNone(t, "historical room", ec)
		if !slices.Equal(got, ids) {
			t.Fatal("delayed read lost historical room")
		}
		old.ReturnSliceSnapshot()
		live, ec := s.DirectTxn().Contents(0)
		requireNone(t, "current room", ec)
		if len(live) != len(ids) || live[0] != 4096 || !slices.Equal(live[1:], ids[:len(ids)-1]) {
			t.Fatal("property publication lost room reordering")
		}
		n, ec := s.DirectTxn().PropertyValue(0, "n")
		requireNone(t, "current value", ec)
		if !n.Identical(types.NewInt(want)) {
			t.Fatalf("readRoom=%t, got %v, want %d", readRoom, n, want)
		}
	}
}

func TestCOWDirectAliasObservationFencesEarlierCut(t *testing.T) {
	s := atomicityFixture(t, 2)
	aliases := func(name string) types.Value { return types.NewList([]types.Value{types.NewStr(name)}) }
	requireNone(t, "define aliases", s.DirectTxn().DefineProperty(0, "aliases", NewProperty(aliases("before"), 0, PropRead|PropWrite, false, true)))
	a, b := s.BeginSnapshot(0), s.BeginSnapshot(0)
	defer a.Release()
	defer b.Release()
	if _, ec := a.PropertyValue(0, "aliases"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	mustSet(t, a, 1, "n", 1)
	requireNone(t, "write aliases", b.SetPropertyValue(0, "aliases", aliases("after")))
	requireNone(t, "commit aliases", b.Commit())
	var observed string
	s.VisitAliasStrings(0, func(alias string) bool { observed = alias; return true })
	if observed != "after" {
		t.Fatalf("alias = %q", observed)
	}
	if ec := a.Commit(); ec != types.E_INVARG || !a.ValidationFailed() {
		t.Fatalf("committed past observed alias: %v", ec)
	}
}

func TestCOWEarlierCutRefusesLateRestaging(t *testing.T) {
	for _, method := range []string{"setter", "cached local"} {
		t.Run(method, func(t *testing.T) {
			s := atomicityFixture(t, 2)
			a, b := s.BeginSnapshot(0), s.BeginSnapshot(0)
			defer a.Release()
			defer b.Release()
			_, ec := a.PropertyValue(0, "n")
			requireNone(t, "input", ec)
			stage := func(n int64) {
				t.Helper()
				if method == "setter" {
					mustSet(t, a, 1, "n", n)
					return
				}
				_, outcome, ec, err := a.WriteLocalProperty(1, "n", types.NewInt(n), func(PropertyView) error { return nil })
				if outcome != LocalWriteDone || ec != types.E_NONE || err != nil || a.cachedLocalProperty(1, "n") == nil {
					t.Fatalf("local staging: %v %v %v", outcome, ec, err)
				}
			}
			stage(1)
			mustSet(t, b, 0, "n", 2)
			requireNone(t, "first publication", b.Commit())
			stage(3)
			if ec := a.Commit(); ec != types.E_INVARG || !a.ValidationFailed() {
				t.Fatalf("late replacement committed at an earlier cut: %v", ec)
			}
			if got, ec := s.DirectTxn().PropertyValue(1, "n"); ec != types.E_NONE || !got.Identical(types.NewInt(0)) {
				t.Fatalf("stale output published: %v %v", got, ec)
			}
		})
	}
}

func TestCOWEarlierCut(t *testing.T) {
	for _, tc := range []string{"independent", "unobserved finish", "observed finish", "suspension", "write skew", "delayed reader", "released reader", "direct read", "checkpoint", "structural gap"} {
		t.Run(tc, func(t *testing.T) {
			s := atomicityFixture(t, 3)
			s.PutTaskRow(7, TaskRow{Status: TaskRowRunning})
			a, b := s.BeginSnapshot(0), s.BeginSnapshot(0)
			defer a.Release()
			defer b.Release()
			if _, ec := a.PropertyValue(0, "n"); ec != types.E_NONE {
				t.Fatal(ec)
			}
			mustSet(t, a, 1, "n", 1)
			if tc == "suspension" {
				a.ReadOwnTaskRow(7)
				a.StageTaskRow(7, TaskRow{By: 7, Status: TaskRowSuspended})
			}
			if tc == "unobserved finish" || tc == "observed finish" {
				a.ReadOwnTaskRow(7)
				a.StageTaskRow(7, TaskRow{By: 7, Status: TaskRowFinished})
				if tc == "observed finish" {
					s.TaskRow(7)
				}
			}
			if tc == "write skew" {
				if _, ec := b.PropertyValue(1, "n"); ec != types.E_NONE {
					t.Fatal(ec)
				}
			}
			if tc == "structural gap" {
				requireNone(t, "rename", s.DirectTxn().SetObjectName(2, "new"))
			}
			mustSet(t, b, 0, "n", 2)
			requireNone(t, "first publisher", b.Commit())
			switch tc {
			case "delayed reader":
				c := s.BeginSnapshot(0)
				defer c.Release()
			case "released reader":
				s.BeginSnapshot(0).Release()
			case "direct read":
				if _, ec := s.DirectTxn().PropertyValue(0, "n"); ec != types.E_NONE {
					t.Fatal(ec)
				}
			case "checkpoint":
				s.CaptureCheckpoint(nil).Close()
			}
			ec := a.Commit()
			if tc == "suspension" {
				if row, ok := s.TaskRow(7); !ok || row.Status != TaskRowRunning {
					t.Fatalf("stale writer published suspension: %+v", row)
				}
			}
			want := tc == "independent" || tc == "unobserved finish"
			if want {
				requireNone(t, "earlier cut", ec)
			} else if ec != types.E_INVARG || !a.ValidationFailed() {
				t.Fatalf("expected validation loss, got %v", ec)
			}
			got, ec := s.DirectTxn().PropertyValue(1, "n")
			requireNone(t, "published slot", ec)
			if got.Identical(types.NewInt(1)) != want {
				t.Fatalf("unexpected value %v", got)
			}
		})
	}
}

func TestCOWPooledReadFencesEarlierCut(t *testing.T) {
	s := atomicityFixture(t, 2)
	writer, other := s.BeginSliceSnapshot(false), s.BeginSliceSnapshot(false)
	if _, ec := writer.PropertyValue(0, "n"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	mustSet(t, writer, 1, "n", 1)
	mustSet(t, other, 0, "n", 2)
	requireNone(t, "first publisher", other.Commit())
	other.ReturnSliceSnapshot()

	// An untracked read still observes a real snapshot. Returning its
	// storage must not let an older writer serialize before that observation.
	reader := s.BeginSliceSnapshot(true)
	for id, want := range []int64{2, 0} {
		got, ec := reader.PropertyValue(types.ObjID(id), "n")
		if ec != types.E_NONE || !got.Identical(types.NewInt(want)) {
			t.Fatalf("read #%d = %v (%v), want %d", id, got, ec, want)
		}
	}
	if !reader.readOnlyMode || reader.propertyReads.len() != 0 {
		t.Fatal("expected untracked read")
	}
	reader.ReturnSliceSnapshot()
	if ec := writer.Commit(); ec != types.E_INVARG || !writer.ValidationFailed() {
		t.Fatalf("committed past pooled read: %v", ec)
	}
	writer.ReturnSliceSnapshot()
	if n := s.ActiveReadTransactions(); n != 0 {
		t.Fatalf("%d reader pins after return", n)
	}
}

func TestCOWDisjointPublicationsKeepOneSnapshotCut(t *testing.T) {
	t.Run("objects", func(t *testing.T) { checkDisjointPublications(t, false) })
	t.Run("task finishes", func(t *testing.T) { checkDisjointPublications(t, true) })
}

func checkDisjointPublications(t *testing.T, finish bool) {
	s := atomicityFixture(t, 2)
	const id types.ObjID = 1
	if finish {
		for _, tid := range []int64{71, 72} {
			s.PutTaskRow(tid, TaskRow{Status: TaskRowRunning})
		}
	}
	a, b := s.BeginSnapshot(0), s.BeginSnapshot(0)
	defer a.Release()
	defer b.Release()
	if finish {
		for i, tx := range []*StoreTxn{a, b} {
			tid := int64(71 + i)
			tx.ReadOwnTaskRow(tid)
			tx.StageTaskRow(tid, TaskRow{Status: TaskRowFinished, By: tid})
		}
	}
	mustSet(t, a, 0, "n", 1)
	mustSet(t, b, id, "n", 1)
	start := a.readTS
	// Hold both writers after visibility, before the old images move to
	// history. Read the same cut across the handoff from ptr to history.
	reader := s.BeginSnapshot(0)
	q, r := s.history.queue(0), s.history.queue(id)
	q.mu.Lock()
	r.mu.Lock()
	unlock := func() { r.mu.Unlock(); q.mu.Unlock() }
	done := make(chan types.ErrorCode, 2)
	wait := func(ready func() bool) {
		t.Helper()
		until := time.Now().Add(5 * time.Second)
		for !ready() {
			if time.Now().After(until) {
				unlock()
				t.Fatal("independent publications failed to overlap")
			}
			runtime.Gosched()
		}
	}
	go func() { done <- a.Commit() }()
	wait(func() bool { return s.clock.Load() == start+1 })
	go func() { done <- b.Commit() }()
	wait(func() bool { return s.load(id).propertyVersion == start+2 })
	before, ec := reader.PropertyValue(id, "n")
	unlock()
	defer reader.Release()
	requireNone(t, "first commit", <-done)
	requireNone(t, "second commit", <-done)
	requireNone(t, "old cut", ec)
	if finish {
		for _, tid := range []int64{71, 72} {
			if _, ok := s.TaskRow(tid); ok {
				t.Fatalf("task %d remains after completion", tid)
			}
		}
	}
	if reader.readTS != start || !before.Identical(types.NewInt(0)) {
		t.Fatalf("snapshot at %d saw %v, want old cut %d", reader.readTS, before, start)
	}
	fresh := s.BeginSnapshot(0)
	defer fresh.Release()
	for _, oid := range []types.ObjID{0, id} {
		old, ec := reader.PropertyValue(oid, "n")
		requireNone(t, "old", ec)
		newValue, ec := fresh.PropertyValue(oid, "n")
		requireNone(t, "fresh", ec)
		if !old.Identical(types.NewInt(0)) || !newValue.Identical(types.NewInt(1)) {
			t.Fatalf("#%d old=%v fresh=%v", oid, old, newValue)
		}
	}
}

func TestPropertyImageOwnershipAfterCommit(t *testing.T) {
	s := oneBodyStore(t)
	mustDefine(t, s.DirectTxn(), 0, "n", 0)
	mustDefine(t, s.DirectTxn(), 0, "other", 0)
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	mustSet(t, tx, 0, "n", 1)
	staged := tx.objects.value(0)
	requireNone(t, "commit", tx.Commit())
	if s.load(0) != staged || tx.owned[0] != 0 {
		t.Fatal("plain property update did not transfer its private image")
	}
	mustSet(t, tx, 0, "n", 2)
	if got, ec := s.DirectTxn().PropertyValue(0, "n"); ec != types.E_NONE || !got.Identical(types.NewInt(1)) {
		t.Fatalf("editing a committed view changed the live slot: %v (%v)", got, ec)
	}
	writer := s.BeginSnapshot(0)
	defer writer.Release()
	mustSet(t, writer, 0, "n", 3)
	mustSet(t, s.DirectTxn(), 0, "other", 4)
	requireNone(t, "merge", writer.Commit())
	if got, ec := s.DirectTxn().PropertyValue(0, "other"); ec != types.E_NONE || !got.Identical(types.NewInt(4)) {
		t.Fatalf("merge lost unrelated concurrent write: %v (%v)", got, ec)
	}
}

// A structural publisher excludes all value commits. The write-skew tests
// separately check exclusion between conflicting value publishers.
func TestCOWCommitWaitsForCommitInFlight(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	a, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject a failed: %v", errCode)
	}
	b, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject b failed: %v", errCode)
	}
	for _, id := range []types.ObjID{a, b} {
		if errCode := store.DirectTxn().DefineProperty(id, "n", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
			t.Fatalf("DefineProperty #%d.n failed: %v", id, errCode)
		}
	}

	tx := store.BeginSnapshot(0)
	defer tx.Release()
	if _, errCode := tx.PropertyValue(b, "n"); errCode != types.E_NONE {
		t.Fatalf("read b.n failed: %v", errCode)
	}
	if errCode := tx.SetPropertyValue(a, "n", types.NewInt(1)); errCode != types.E_NONE {
		t.Fatalf("write a.n failed: %v", errCode)
	}

	store.commitMu.Lock()
	done := make(chan types.ErrorCode, 1)
	go func() {
		done <- tx.Commit()
	}()

	select {
	case errCode := <-done:
		store.commitMu.Unlock()
		t.Fatalf("Commit completed while another commit was in flight: %v", errCode)
	case <-time.After(50 * time.Millisecond):
	}

	store.commitMu.Unlock()
	if errCode := <-done; errCode != types.E_NONE {
		t.Fatalf("Commit after the other commit finished failed: %v", errCode)
	}
}

// TestCOWDisjointCommitsRaceFree is the Phase-0 go/no-go race gate.
//
// It runs many goroutines committing DISJOINT property-value writes (each writer
// owns its own object) through StoreTxn.Commit — which takes the decentralized
// COW publish path — WHILE other goroutines hammer the RAW Store.* reader funnel
// (PropertyValue / FindProperty / ObjectName / Parents) on the SAME objects.
//
// Under the per-object-LOCK prototype this exact shape FAILED under -race: a raw
// reader read a live object's mutable Property fields under store.mu.RLock while a
// committer mutated them in place under store.mu.RLock + a per-object lock, and
// RLock does not exclude RLock. Under COW the committer publishes a NEW immutable
// image and never mutates the old one the reader Loaded, so this MUST be clean
// under -race. Run with: go test -race -run TestCOWDisjointCommitsRaceFree ./db/store
func TestCOWDisjointCommitsRaceFree(t *testing.T) {
	const (
		nObjects    = 16
		nWriters    = 16 // one writer goroutine per object (disjoint footprints)
		nReaders    = 16
		commitsEach = 200
		readsEach   = 2000
	)

	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	ids := make([]types.ObjID, nObjects)
	for i := 0; i < nObjects; i++ {
		id, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
		if errCode != types.E_NONE {
			t.Fatalf("CreateObject failed: %v", errCode)
		}
		if errCode := store.DirectTxn().DefineProperty(id, "counter", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
			t.Fatalf("DefineProperty failed: %v", errCode)
		}
		ids[i] = id
	}

	var wg sync.WaitGroup
	var stop atomic.Bool

	// Disjoint writers: each commits property-value writes to its own object via the
	// decentralized COW path.
	for w := 0; w < nWriters; w++ {
		id := ids[w%nObjects]
		wg.Add(1)
		go func(id types.ObjID) {
			defer wg.Done()
			for c := 0; c < commitsEach; c++ {
				tx := store.BeginSnapshot(0)
				if errCode := tx.SetPropertyValue(id, "counter", types.NewInt(int64(c))); errCode != types.E_NONE {
					t.Errorf("SetPropertyValue failed: %v", errCode)
					return
				}
				// Property-value-only, not liveMutated => decentralized COW publish.
				if errCode := tx.Commit(); errCode != types.E_NONE {
					t.Errorf("Commit failed: %v", errCode)
					return
				}
			}
		}(id)
	}

	// Raw readers: hammer the txn==nil reader funnel concurrently with the publishes.
	for r := 0; r < nReaders; r++ {
		wg.Add(1)
		go func(seed int) {
			defer wg.Done()
			for i := 0; i < readsEach && !stop.Load(); i++ {
				id := ids[(seed+i)%nObjects]
				_, _ = store.DirectTxn().PropertyValue(id, "counter")
				_, _ = store.DirectTxn().FindProperty(id, "counter")
				_, _ = store.DirectTxn().ObjectName(id)
				_, _ = store.DirectTxn().Parents(id)
			}
		}(r)
	}

	wg.Wait()
	stop.Store(true)

	// Sanity: every object still resolves its counter property (no corruption).
	for _, id := range ids {
		if _, errCode := store.DirectTxn().PropertyValue(id, "counter"); errCode != types.E_NONE {
			t.Fatalf("post-run PropertyValue(#%d) failed: %v", id, errCode)
		}
	}
}

// TestCOWDisjointMixedKindCommitsRaceFree extends the Phase-0 race gate to the
// Phase-1 decentralized write kinds. Each disjoint writer goroutine owns its own
// object and commits, via the decentralized COW path, a MIX of the new kinds in one
// txn — scalar (name + flag), relationship (location), property-value and
// verb-code. Separate definition-deletion writers run alongside them while raw
// readers hammer the txn==nil reader funnel
// (ObjectName / ObjectFlags / Location / PropertyValue / FindVerb / Parents) on the
// SAME objects. Under COW every commit publishes a NEW immutable image and never
// mutates the old one a reader Loaded, so this MUST be clean under -race.
// Run with: go test -race -run TestCOWDisjointMixedKindCommitsRaceFree ./db/store
func TestCOWDisjointMixedKindCommitsRaceFree(t *testing.T) {
	const (
		nObjects    = 16
		nReaders    = 16
		commitsEach = 200
		readsEach   = 2000
	)

	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	// A couple of distinct location targets so relationship writes vary.
	locA, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject locA failed: %v", errCode)
	}
	locB, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject locB failed: %v", errCode)
	}

	// The four definition writers must own separate objects: their property
	// scans otherwise conflict legitimately with the ordinary value writers.
	ids := make([]types.ObjID, nObjects+4)
	for i := range ids {
		id, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
		if errCode != types.E_NONE {
			t.Fatalf("CreateObject failed: %v", errCode)
		}
		// Stable reader targets plus a scratch definition for the deletion lane.
		if errCode := store.DirectTxn().DefineProperty(id, "counter", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
			t.Fatalf("DefineProperty counter failed: %v", errCode)
		}
		if errCode := store.DirectTxn().DefineProperty(id, "scratch", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
			t.Fatalf("DefineProperty scratch failed: %v", errCode)
		}
		if _, errCode := store.AddVerb(id, NewVerb([]string{"look"}, 0, VerbRead|VerbExecute, VerbArgs{}, []string{"return 1;"})); errCode != types.E_NONE {
			t.Fatalf("AddVerb failed: %v", errCode)
		}
		ids[i] = id
	}

	var wg sync.WaitGroup
	var stop atomic.Bool

	// Disjoint writers: each commits a mix of decentralized write kinds to its own
	// object in a single txn (scalar + relationship + property-value + verb-code).
	for w := 0; w < nObjects; w++ {
		id := ids[w]
		wg.Add(1)
		go func(id types.ObjID, seed int) {
			defer wg.Done()
			for c := 0; c < commitsEach; c++ {
				tx := store.BeginSnapshot(0)
				if errCode := tx.SetObjectName(id, "obj"); errCode != types.E_NONE {
					t.Errorf("SetObjectName failed: %v", errCode)
					return
				}
				if errCode := tx.SetObjectFlag(id, FlagRead, c%2 == 0); errCode != types.E_NONE {
					t.Errorf("SetObjectFlag failed: %v", errCode)
					return
				}
				loc := locA
				if c%2 == 0 {
					loc = locB
				}
				if errCode := tx.SetObjectLocationRaw(id, loc); errCode != types.E_NONE {
					t.Errorf("SetObjectLocationRaw failed: %v", errCode)
					return
				}
				if errCode := tx.SetPropertyValue(id, "counter", types.NewInt(int64(c))); errCode != types.E_NONE {
					t.Errorf("SetPropertyValue failed: %v", errCode)
					return
				}
				if errCode := tx.SetVerbCode(id, "look", []string{"return " + string(rune('0'+c%10)) + ";"}); errCode != types.E_NONE {
					t.Errorf("SetVerbCode failed: %v", errCode)
					return
				}
				// No anonymous target and !liveMutated => the shared-lock
				// route publishes new immutable images.
				if errCode := tx.Commit(); errCode != types.E_NONE {
					t.Errorf("Commit failed: %v", errCode)
					return
				}
			}
		}(id, w)
	}

	// Separate definition deletes run concurrently with value writers/readers.
	// Clearing an inherited value retains its metadata slot and is not a
	// definition deletion, so exercise the actual deletion producer here.
	delIDs := ids[nObjects:]
	for _, id := range delIDs {
		wg.Add(1)
		go func(id types.ObjID) {
			defer wg.Done()
			for c := 0; c < commitsEach/4; c++ {
				tx := store.BeginSnapshot(0)
				if errCode := tx.DeleteDefinedProperty(id, "scratch"); errCode != types.E_NONE {
					tx.Release()
					t.Errorf("delete scratch: %v", errCode)
					return
				}
				errCode := tx.Commit()
				tx.Release()
				if errCode != types.E_NONE {
					t.Errorf("commit scratch deletion: %v", errCode)
					return
				}
				if ec := store.DirectTxn().DefineProperty(id, "scratch", NewProperty(types.NewInt(int64(c)), 0, PropRead|PropWrite, false, true)); ec != types.E_NONE {
					t.Errorf("redefine scratch: %v", ec)
					return
				}
			}
		}(id)
	}

	// Raw readers: hammer the txn==nil reader funnel concurrently with the publishes.
	for r := 0; r < nReaders; r++ {
		wg.Add(1)
		go func(seed int) {
			defer wg.Done()
			for i := 0; i < readsEach && !stop.Load(); i++ {
				id := ids[(seed+i)%len(ids)]
				_, _ = store.DirectTxn().ObjectName(id)
				_, _ = store.DirectTxn().ObjectFlags(id)
				_, _ = store.DirectTxn().Location(id)
				_, _ = store.DirectTxn().PropertyValue(id, "counter")
				_, _, _ = store.DirectTxn().FindVerb(id, "look")
				_, _ = store.DirectTxn().Parents(id)
			}
		}(r)
	}

	wg.Wait()
	stop.Store(true)

	// Sanity: every object still resolves its counter property and look verb.
	for _, id := range ids {
		if _, errCode := store.DirectTxn().PropertyValue(id, "counter"); errCode != types.E_NONE {
			t.Fatalf("post-run PropertyValue(#%d) failed: %v", id, errCode)
		}
		if _, _, err := store.DirectTxn().FindVerb(id, "look"); err != nil {
			t.Fatalf("post-run FindVerb(#%d) failed: %v", id, err)
		}
	}
}

// TestCOWSameObjectCommitsSerialize exercises the OTHER serialization edge: many
// writers each incrementing one property of the SAME object, retrying a commit
// that loses validation. Every increment must land exactly once, so the final
// value is the number of increments; a lost update leaves it short. Under -race
// this must be clean.
func TestCOWSameObjectCommitsSerialize(t *testing.T) {
	const (
		nWriters    = 16
		commitsEach = 50
	)
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	id, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject failed: %v", errCode)
	}
	if errCode := store.DirectTxn().DefineProperty(id, "counter", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty failed: %v", errCode)
	}

	var wg sync.WaitGroup
	for w := 0; w < nWriters; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for c := 0; c < commitsEach; c++ {
				for {
					tx := store.BeginSnapshot(0)
					value, errCode := tx.PropertyValue(id, "counter")
					if errCode != types.E_NONE {
						t.Errorf("PropertyValue failed: %v", errCode)
						tx.Release()
						return
					}
					if errCode := tx.SetPropertyValue(id, "counter", types.NewInt(value.Int()+1)); errCode != types.E_NONE {
						t.Errorf("SetPropertyValue failed: %v", errCode)
						tx.Release()
						return
					}
					errCode = tx.Commit()
					lost := tx.ValidationFailed()
					tx.Release()
					if errCode == types.E_NONE {
						break
					}
					// Losing validation to a concurrent same-object committer is the
					// optimistic contract; retry from a fresh snapshot.
					if !lost {
						t.Errorf("Commit failed: %v", errCode)
						return
					}
				}
			}
		}()
	}
	wg.Wait()

	value, errCode := store.DirectTxn().PropertyValue(id, "counter")
	if errCode != types.E_NONE {
		t.Fatalf("post-run PropertyValue failed: %v", errCode)
	}
	if got, want := value.Int(), int64(nWriters*commitsEach); got != want {
		t.Fatalf("counter = %d after %d committed increments, want %d", got, want, want)
	}
}
