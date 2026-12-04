package store

import (
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/types"
)

// TestHistoryGCConcurrentReadersKeepLiveObjects is the issue #31 A/B workload
// reduced to a CI regression: eight writers advance live object versions while
// eight readers repeatedly open snapshots and assert that #1..#3, which are never
// recycled, never disappear. History pruning remains enabled throughout.
func TestHistoryGCConcurrentReadersKeepLiveObjects(t *testing.T) {
	const (
		writerCount     = 8
		readerCount     = 8
		writesPerWriter = 1_000
		firstObject     = types.ObjID(1)
		liveObjectCount = 3
	)

	store := NewStore()
	for id := types.ObjID(0); id <= liveObjectCount; id++ {
		if err := store.Add(NewObject(id, 0)); err != nil {
			t.Fatalf("Add #%d failed: %v", id, err)
		}
	}

	var writerWG sync.WaitGroup
	var readerWG sync.WaitGroup
	start := make(chan struct{})
	var writersDone atomic.Bool
	var reads atomic.Uint64
	var commits atomic.Uint64
	var spuriousInvalid atomic.Uint64
	var unexpected atomic.Uint64

	for writer := 0; writer < writerCount; writer++ {
		writerWG.Add(1)
		go func(writer int) {
			defer writerWG.Done()
			<-start
			for attempt := 0; attempt < writesPerWriter; attempt++ {
				id := firstObject + types.ObjID((writer+attempt)%liveObjectCount)
				name := "odd"
				if attempt%2 == 0 {
					name = "even"
				}
				tx := store.BeginSnapshot(0)
				errCode := tx.SetObjectName(id, name)
				if errCode == types.E_NONE {
					errCode = tx.Commit()
				}
				tx.Release()
				switch errCode {
				case types.E_NONE:
					commits.Add(1)
				case types.E_INVARG:
					// Expected optimistic conflict between writers of the same object.
				case types.E_INVIND:
					spuriousInvalid.Add(1)
				default:
					unexpected.Add(1)
				}
			}
		}(writer)
	}

	for range readerCount {
		readerWG.Add(1)
		go func() {
			defer readerWG.Done()
			<-start
			for !writersDone.Load() {
				tx := store.BeginSnapshot(0)
				for offset := range liveObjectCount {
					id := firstObject + types.ObjID(offset)
					_, errCode := tx.ObjectName(id)
					reads.Add(1)
					switch errCode {
					case types.E_NONE:
					case types.E_INVIND:
						spuriousInvalid.Add(1)
					default:
						unexpected.Add(1)
					}
				}
				tx.Release()
			}
		}()
	}

	close(start)
	writerWG.Wait()
	writersDone.Store(true)
	readerWG.Wait()

	if got := spuriousInvalid.Load(); got != 0 {
		t.Fatalf("concurrent reads/writes returned E_INVIND %d times for live #1..#3, want 0", got)
	}
	if got := unexpected.Load(); got != 0 {
		t.Fatalf("concurrent reads/writes returned %d unexpected errors", got)
	}
	if got := commits.Load(); got == 0 {
		t.Fatal("concurrent workload committed no writes")
	}
	if got := reads.Load(); got == 0 {
		t.Fatal("concurrent workload completed no reads")
	}
	t.Logf("history pruning kept live objects visible across %d commits and %d reads", commits.Load(), reads.Load())
}

// A reader that has entered registration must finish before the floor scan.
// Its snapshot must stay visible through later object publication and pruning.
func TestHistoryFloorDoesNotMissCompletedReaderDuringScan(t *testing.T) {
	previousProcs := runtime.GOMAXPROCS(1)
	t.Cleanup(func() { runtime.GOMAXPROCS(previousProcs) })

	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	if ec := store.DirectTxn().SetObjectName(0, "original"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	readerTS := store.clock.Load()

	blockedShard := &store.readers.shards[readerTS&(readTSShardCount-1)]
	blockedShard.mu.Lock()
	shardLocked := true
	t.Cleanup(func() {
		if shardLocked {
			blockedShard.mu.Unlock()
		}
	})

	readerDone := make(chan *StoreTxn, 1)
	go func() { readerDone <- store.BeginSnapshot(0) }()
	// One Gosched does not guarantee the reader runs: the scheduler can resume
	// this goroutine from the global run queue first. Yield until the reader
	// holds a gate shard.
	registered := false
	for deadline := time.Now().Add(5 * time.Second); !registered && time.Now().Before(deadline); {
		runtime.Gosched()
		for i := range store.readers.floorMu.shards {
			shard := &store.readers.floorMu.shards[i].mu
			if !shard.TryLock() {
				registered = true
				break
			}
			shard.Unlock()
		}
	}
	if !registered {
		t.Fatal("reader did not enter the registration gate")
	}

	floorDone := make(chan uint64, 1)
	go func() { floorDone <- store.historyFloor() }()
	runtime.Gosched()
	select {
	case <-floorDone:
		t.Fatal("floor scan passed a reader still registering")
	default:
	}

	blockedShard.mu.Unlock()
	shardLocked = false
	var reader *StoreTxn
	select {
	case reader = <-readerDone:
	case <-time.After(5 * time.Second):
		t.Fatal("reader registration did not complete")
	}
	defer reader.Release()
	select {
	case floor := <-floorDone:
		if floor != readerTS {
			t.Fatalf("floor = %d, want reader timestamp %d", floor, readerTS)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("floor scan did not complete")
	}
	if ec := store.DirectTxn().SetObjectName(0, "updated"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	middle := store.BeginSnapshot(0)
	defer middle.Release()
	if ec := store.DirectTxn().SetObjectName(0, "latest"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if got, ec := reader.ObjectName(0); ec != types.E_NONE || got != "original" {
		t.Fatalf("old snapshot read %q (%v), want original", got, ec)
	}
	if got, ec := middle.ObjectName(0); ec != types.E_NONE || got != "updated" {
		t.Fatalf("middle snapshot read %q (%v), want updated", got, ec)
	}
}

// historyLen returns the number of retained old versions for id (test-only).
func (s *Store) historyLen(id types.ObjID) int {
	s.history.mu.Lock()
	defer s.history.mu.Unlock()
	return len(s.history.byID[id])
}

// activeFloorCount returns the number of distinct live readTS registrations
// (test-only). Used to assert the floor registry is not leaking.
func (s *Store) activeFloorCount() int {
	n := 0
	for i := range s.readers.shards {
		sh := &s.readers.shards[i]
		sh.mu.Lock()
		n += sh.distinctLocked()
		sh.mu.Unlock()
	}
	return n
}

// TestHistoryGCKeepsLongReaderSnapshotThenPrunes is the Phase 4 gate: a long-lived
// read transaction opened at an OLD readTS must keep reading its snapshot value
// across many newer commits (the live-read floor pins its needed history entry),
// and once that reader is released the now-dead history must shrink under the next
// commit's prune (bounded growth — not append-only forever).
func TestHistoryGCKeepsLongReaderSnapshotThenPrunes(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "n", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty failed: %v", errCode)
	}

	// Commit a known baseline value the long reader will snapshot.
	base := store.BeginSnapshot(0)
	if errCode := base.SetPropertyValue(0, "n", types.NewInt(1)); errCode != types.E_NONE {
		t.Fatalf("baseline SetPropertyValue failed: %v", errCode)
	}
	if errCode := base.Commit(); errCode != types.E_NONE {
		t.Fatalf("baseline Commit failed: %v", errCode)
	}
	base.Release()

	// Open the LONG-LIVED reader at the OLD readTS (sees n==1). It stays live.
	reader := store.BeginSnapshot(0)
	prop, errCode := reader.FindProperty(0, "n")
	if errCode != types.E_NONE {
		t.Fatalf("reader initial FindProperty failed: %v", errCode)
	}
	if got := prop.Value.Int(); got != 1 {
		t.Fatalf("reader initial value = %d, want 1", got)
	}

	// Do MANY newer commits on the same property. Each pushes the prior image into
	// history; the long reader's needed entry (n==1) must NOT be pruned out from
	// under it because the floor == reader.readTS pins it.
	const commits = 200
	for i := 2; i <= commits+1; i++ {
		w := store.BeginSnapshot(0)
		if errCode := w.SetPropertyValue(0, "n", types.NewInt(int64(i))); errCode != types.E_NONE {
			t.Fatalf("commit %d SetPropertyValue failed: %v", i, errCode)
		}
		if errCode := w.Commit(); errCode != types.E_NONE {
			t.Fatalf("commit %d Commit failed: %v", i, errCode)
		}
		w.Release()

		// (a) The long reader STILL reads its snapshot value across every commit.
		prop, errCode := reader.FindProperty(0, "n")
		if errCode != types.E_NONE {
			t.Fatalf("reader FindProperty after commit %d failed: %v", i, errCode)
		}
		if got := prop.Value.Int(); got != 1 {
			t.Fatalf("reader value after commit %d = %d, want stable 1 (pruned out from under live reader!)", i, got)
		}
	}

	// While the reader is live at the OLD readTS, the floor == reader.readTS pins the
	// reader's snapshot entry; the version EQUAL to the floor is the newest-<=floor
	// that is retained, and all stale versions strictly below it are gone. The
	// intermediate images above the floor are kept until the history is pruned to
	// its readers (history_reader_prune_test.go bounds that). The key GC
	// property proven here: the entries strictly OLDER than the reader's snapshot
	// (e.g. the n==0 baseline) are NOT retained even though they were committed.
	liveLen := store.historyLen(0)
	if liveLen < 1 {
		t.Fatalf("history length while reader live = %d, want >=1 (reader's snapshot must be retained)", liveLen)
	}
	// The baseline n==0 version (ts strictly below the reader's snapshot ts) must have
	// been pruned: history holds at most `commits` images (snapshot + intermediates),
	// never the +1 that would mean the dead pre-snapshot version was kept.
	if liveLen > commits {
		t.Fatalf("history length while reader live = %d, want <= %d (pre-snapshot dead version not pruned)", liveLen, commits)
	}

	// The live reader still reads its snapshot one final time before release.
	prop, errCode = reader.FindProperty(0, "n")
	if errCode != types.E_NONE {
		t.Fatalf("reader final FindProperty failed: %v", errCode)
	}
	if got := prop.Value.Int(); got != 1 {
		t.Fatalf("reader final value = %d, want 1", got)
	}

	// (b) Release the long reader: now NO live txn pins the old versions. The floor
	// rises to the clock. The next commit's prune must shrink history to the bound
	// (only the newest-<=floor version is retained; everything older is dead).
	reader.Release()

	w := store.BeginSnapshot(0)
	if errCode := w.SetPropertyValue(0, "n", types.NewInt(9999)); errCode != types.E_NONE {
		t.Fatalf("post-release SetPropertyValue failed: %v", errCode)
	}
	if errCode := w.Commit(); errCode != types.E_NONE {
		t.Fatalf("post-release Commit failed: %v", errCode)
	}
	// w is itself live during its own commit, but it registered at the current clock,
	// and the prune samples the floor AFTER the append, so its readTS does not pin the
	// old versions below it. Release it too, then confirm the dead history is gone.
	w.Release()

	afterLen := store.historyLen(0)
	if afterLen > liveLen {
		t.Fatalf("history length after reader release = %d, did not shrink below live length %d (dead history leaked)", afterLen, liveLen)
	}
	// Concretely: with no reader below the newest version, at most one old version
	// (the newest <= floor) is retained.
	if afterLen > 1 {
		t.Fatalf("history length after reader release = %d, want <=1 (dead versions not pruned)", afterLen)
	}

	// The live value is the last write; new readers see it.
	live, errCode := store.DirectTxn().PropertyValue(0, "n")
	if errCode != types.E_NONE {
		t.Fatalf("live PropertyValue failed: %v", errCode)
	}
	if got := live.Int(); got != 9999 {
		t.Fatalf("live value = %d, want 9999", got)
	}

	// The floor registry must not leak: every begun txn was Released.
	if n := store.activeFloorCount(); n != 0 {
		t.Fatalf("active floor registrations = %d, want 0 (registration leak)", n)
	}
}

// TestHistoryGCRegistryDeregistersOnRelease asserts the readTS multiset tracks and
// releases registrations correctly, including duplicate readTS values.
func TestHistoryGCRegistryDeregistersOnRelease(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}

	a := store.BeginSnapshot(0)
	b := store.BeginSnapshot(0) // same readTS as a (no commits between) -> multiset count 2
	if got := store.activeFloorCount(); got != 1 {
		t.Fatalf("distinct active readTS = %d, want 1 (a and b share readTS)", got)
	}

	a.Release()
	// b still holds the same readTS, so the key must remain.
	if got := store.activeFloorCount(); got != 1 {
		t.Fatalf("distinct active readTS after releasing a = %d, want 1 (b still live)", got)
	}
	b.Release()
	if got := store.activeFloorCount(); got != 0 {
		t.Fatalf("distinct active readTS after releasing both = %d, want 0", got)
	}

	// Double Release is a no-op (idempotent), must not drive the count negative.
	a.Release()
	b.Release()
	if got := store.activeFloorCount(); got != 0 {
		t.Fatalf("distinct active readTS after double release = %d, want 0", got)
	}
}

func TestCOWHistoryDoesNotShareCollectionsWithLiveImage(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "n", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty failed: %v", errCode)
	}

	reader := store.BeginSnapshot(0)
	defer reader.Release()

	writer := store.BeginSnapshot(0)
	if errCode := writer.SetPropertyValue(0, "n", types.NewInt(1)); errCode != types.E_NONE {
		t.Fatalf("SetPropertyValue failed: %v", errCode)
	}
	if errCode := writer.Commit(); errCode != types.E_NONE {
		t.Fatalf("Commit failed: %v", errCode)
	}
	writer.Release()

	if _, errCode := store.AddVerb(0, NewVerb([]string{"later"}, 0, VerbRead|VerbExecute, VerbArgs{}, nil)); errCode != types.E_NONE {
		t.Fatalf("AddVerb failed: %v", errCode)
	}

	if verb, _, err := reader.FindVerb(0, "later"); err == nil {
		t.Fatalf("reader found verb added after its snapshot: %#v", verb)
	}
}
