package store

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// taskRowStore is a store with one object carrying one property, for task-row
// tests that also read or write object state.
func taskRowStore(t *testing.T) *Store {
	t.Helper()
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "scratch", NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty failed: %v", errCode)
	}
	return store
}

func recordTaskRows(store *Store) *[]PublishedTaskRow {
	var published []PublishedTaskRow
	store.SetTaskRowObserver(func(rows []PublishedTaskRow) {
		published = append(published, rows...)
	})
	return &published
}

func TestTaskRowRepeatableRead(t *testing.T) {
	store := NewStore()
	version := store.PutTaskRow(7, TaskRow{Owner: 3, Status: TaskRowQueued, Value: types.NewInt(5), By: 8})
	tx := store.BeginSnapshot(0)
	defer tx.Release()
	if _, found := tx.ReadTaskRow(7); !found {
		t.Fatal("initial row missing")
	}
	if _, found := tx.ReadTaskRow(9); found {
		t.Fatal("unexpected initial row")
	}
	direct := store.DirectTxn()
	direct.StageTaskRow(7, TaskRow{Owner: 3, Status: TaskRowQueued, Value: types.NewInt(6), By: 9})
	direct.StageTaskRow(9, TaskRow{Owner: 3, Status: TaskRowRunning})
	if row, found := direct.ReadTaskRow(7); !found || row.Value.Int() != 6 {
		t.Errorf("direct read = %+v, present %v; want updated row", row, found)
	}
	if row, found := tx.ReadTaskRow(7); !found || row.Version != version || row.Value.Int() != 5 || row.By != 8 {
		t.Errorf("repeated read = %+v, present %v; want version %d, value 5, by 8", row, found, version)
	}
	if row, found := tx.ReadTaskRow(9); found {
		t.Errorf("repeated missing read = %+v; want absent", row)
	}
	direct.StageTaskRow(7, TaskRow{Status: TaskRowFinished})
	if row, found := tx.ReadTaskRow(7); !found || row.Version != version {
		t.Errorf("read after removal = %+v, present %v; want version %d", row, found, version)
	}
	if errCode := tx.Commit(); errCode != types.E_NONE {
		t.Errorf("read-only commit = %v", errCode)
	}
}

func TestTaskRowRepeatableReadAcrossHotRenewal(t *testing.T) {
	store := NewStore()
	version := store.PutTaskRow(7, TaskRow{Owner: 3, Status: TaskRowSuspended})
	tx := store.BeginSnapshot(0)
	defer tx.Release()
	if _, found := tx.ReadTaskRow(7); !found {
		t.Fatal("initial row missing")
	}
	next := tx.renewAtCurrentClock(nil)
	if next == nil {
		t.Fatal("renewal refused while the observed row was unchanged")
	}
	defer next.Release()
	store.RemoveTaskRow(7)
	if row, found := next.ReadTaskRow(7); !found || row.Version != version {
		t.Errorf("read after renewal = %+v, present %v; want version %d", row, found, version)
	}
	next.StageTaskRow(8, TaskRow{Owner: 3, Status: TaskRowRunning})
	if errCode := next.Commit(); errCode != types.E_INVARG || !next.ValidationFailed() {
		t.Errorf("commit after renewal = %v, validation failed %v; want task-row conflict", errCode, next.ValidationFailed())
	}
}

func TestTaskRowCommitPublishesStagedRow(t *testing.T) {
	store := taskRowStore(t)
	published := recordTaskRows(store)
	before := store.PutTaskRow(7, TaskRow{Owner: 3, Status: TaskRowSuspended})

	tx := store.BeginSnapshot(0)
	defer tx.Release()
	row, ok := tx.ReadTaskRow(7)
	if !ok || row.Status != TaskRowSuspended || row.Owner != 3 || row.Version != before {
		t.Fatalf("ReadTaskRow = %+v, %v; want the suspended row at version %d", row, ok, before)
	}
	tx.StageTaskRow(7, TaskRow{Owner: 3, Status: TaskRowQueued, Value: types.NewInt(5), By: 9})
	if errCode := tx.Commit(); errCode != types.E_NONE {
		t.Fatalf("Commit = %v", errCode)
	}
	live, ok := store.TaskRow(7)
	if !ok || live.Status != TaskRowQueued || live.Value.Int() != 5 || live.By != 9 || live.Version <= before {
		t.Fatalf("live row = %+v, %v; want queued with 5 by 9 at a newer version", live, ok)
	}
	if len(*published) != 1 || (*published)[0].ID != 7 || (*published)[0].Version != live.Version {
		t.Fatalf("published = %+v, want the one committed row", *published)
	}
}

// Two transactions that read one row and both write it: the second to commit
// loses validation, and its retry reads what the first wrote.
func TestTaskRowConcurrentWritersConflict(t *testing.T) {
	store := taskRowStore(t)
	store.PutTaskRow(7, TaskRow{Owner: 3, Status: TaskRowSuspended})

	first, second := store.BeginSnapshot(0), store.BeginSnapshot(0)
	defer first.Release()
	defer second.Release()
	for _, tx := range []*StoreTxn{first, second} {
		if _, ok := tx.ReadTaskRow(7); !ok {
			t.Fatal("row missing")
		}
		tx.StageTaskRow(7, TaskRow{Owner: 3, Status: TaskRowKilled})
	}
	if errCode := first.Commit(); errCode != types.E_NONE {
		t.Fatalf("first Commit = %v", errCode)
	}
	if errCode := second.Commit(); errCode != types.E_INVARG || !second.ValidationFailed() {
		t.Fatalf("second Commit = %v (validation failed %v), want a validation conflict", errCode, second.ValidationFailed())
	}
	retry := store.BeginSnapshot(0)
	defer retry.Release()
	if row, ok := retry.ReadTaskRow(7); !ok || row.Status != TaskRowKilled {
		t.Fatalf("retry reads %+v, %v; want the killed row", row, ok)
	}
}

func TestTaskRowReadsStagedWrite(t *testing.T) {
	store := taskRowStore(t)
	tx := store.BeginSnapshot(0)
	defer tx.Release()
	tx.StageTaskRow(4, TaskRow{Owner: 2, Status: TaskRowRunning})
	if row, ok := tx.ReadTaskRow(4); !ok || row.Status != TaskRowRunning {
		t.Fatalf("ReadTaskRow after stage = %+v, %v; want the staged row", row, ok)
	}
	tx.StageTaskRow(4, TaskRow{Status: TaskRowFinished})
	if row, ok := tx.ReadTaskRow(4); ok {
		t.Fatalf("ReadTaskRow after staging finished = %+v, want no row", row)
	}
	if _, ok := store.TaskRow(4); ok {
		t.Fatal("staged row is visible before commit")
	}
}

func TestTaskRowFinishedCommitRemovesRow(t *testing.T) {
	store := taskRowStore(t)
	published := recordTaskRows(store)
	store.PutTaskRow(7, TaskRow{Owner: 3, Status: TaskRowRunning})
	tx := store.BeginSnapshot(0)
	defer tx.Release()
	tx.ReadTaskRow(7)
	tx.StageTaskRow(7, TaskRow{Status: TaskRowFinished})
	if errCode := tx.Commit(); errCode != types.E_NONE {
		t.Fatalf("Commit = %v", errCode)
	}
	if row, ok := store.TaskRow(7); ok {
		t.Fatalf("row after finishing = %+v, want removed", row)
	}
	if len(*published) != 1 || (*published)[0].Status != TaskRowFinished {
		t.Fatalf("published = %+v, want the finished row", *published)
	}
}

// A row read as missing conflicts with a row inserted before the commit.
func TestTaskRowMissingReadConflictsWithInsert(t *testing.T) {
	store := taskRowStore(t)
	tx := store.BeginSnapshot(0)
	defer tx.Release()
	if _, ok := tx.ReadTaskRow(9); ok {
		t.Fatal("row 9 exists")
	}
	tx.StageTaskRow(10, TaskRow{Owner: 1, Status: TaskRowRunning})
	store.PutTaskRow(9, TaskRow{Owner: 1, Status: TaskRowRunning})
	if errCode := tx.Commit(); errCode != types.E_INVARG || !tx.ValidationFailed() {
		t.Fatalf("Commit = %v, want a validation conflict on the inserted row", errCode)
	}
}

func TestTaskRowOnlyCommitRejectsObjectTaskWriteSkew(t *testing.T) {
	store := taskRowStore(t)
	published := recordTaskRows(store)
	version := store.PutTaskRow(7, TaskRow{Owner: 3, Status: TaskRowSuspended})

	killer, writer := store.BeginSnapshot(0), store.BeginSnapshot(0)
	defer killer.Release()
	defer writer.Release()

	if value, errCode := killer.PropertyValue(0, "scratch"); errCode != types.E_NONE || value.Int() != 1 {
		t.Fatalf("killer reads scratch = %v, %v; want 1", value, errCode)
	}
	row, ok := killer.ReadTaskRow(7)
	if !ok || !row.Live() {
		t.Fatalf("kill target = %+v, %v; want a live row", row, ok)
	}
	row.Status = TaskRowKilled
	killer.StageTaskRow(7, row)

	if observed, ok := writer.ReadTaskRow(7); !ok || !observed.Live() {
		t.Fatalf("writer observes task = %+v, %v; want a live row", observed, ok)
	}
	if errCode := writer.SetPropertyValue(0, "scratch", types.NewInt(2)); errCode != types.E_NONE {
		t.Fatalf("writer SetPropertyValue = %v", errCode)
	}
	if errCode := writer.Commit(); errCode != types.E_NONE {
		t.Fatalf("writer Commit = %v", errCode)
	}
	if errCode := killer.Commit(); errCode == types.E_NONE || !killer.ValidationFailed() {
		t.Fatalf("killer Commit = %v (validation failed %v), want a conflict on scratch", errCode, killer.ValidationFailed())
	}
	if live, ok := store.TaskRow(7); !ok || live.Status != TaskRowSuspended || live.Version != version {
		t.Fatalf("live task = %+v, %v; want the original suspended row", live, ok)
	}
	if len(*published) != 0 {
		t.Fatalf("published = %+v, want no task rows", *published)
	}
}

// A commit that also writes object state validates every read, task rows
// included.
func TestTaskRowMixedCommitValidatesTaskReads(t *testing.T) {
	store := taskRowStore(t)
	store.PutTaskRow(7, TaskRow{Owner: 3, Status: TaskRowRunning})
	tx := store.BeginSnapshot(0)
	defer tx.Release()
	tx.ReadTaskRow(7)
	if errCode := tx.SetPropertyValue(0, "scratch", types.NewInt(3)); errCode != types.E_NONE {
		t.Fatalf("SetPropertyValue = %v", errCode)
	}
	store.PutTaskRow(7, TaskRow{Owner: 3, Status: TaskRowKilled})
	tx.StageTaskRow(7, TaskRow{Owner: 3, Status: TaskRowSuspended})
	if errCode := tx.Commit(); errCode != types.E_INVARG || !tx.ValidationFailed() {
		t.Fatalf("Commit = %v, want a validation conflict on the task row", errCode)
	}
	if value, _ := store.DirectTxn().PropertyValue(0, "scratch"); value.Int() != 1 {
		t.Fatalf("scratch = %v, want the lost commit unpublished", value)
	}
}

// A commit boundary ends the transaction's task-row reads, like its object
// reads: they were validated by the commit that published. The renewed
// transaction must not lose to what followed from that publication, such as
// the killed task's row being removed when it settles.
func TestCommitAndRenewStartsFreshTaskRowReads(t *testing.T) {
	store := taskRowStore(t)
	store.PutTaskRow(7, TaskRow{Owner: 3, Status: TaskRowSuspended})
	store.PutTaskRow(8, TaskRow{Owner: 3, Status: TaskRowSuspended})
	tx := store.BeginSnapshot(0)
	tx.ReadTaskRow(7)
	tx.StageTaskRow(7, TaskRow{Owner: 3, Status: TaskRowKilled})
	next, published, errCode := tx.CommitAndRenew()
	if errCode != types.E_NONE || !published {
		t.Fatalf("CommitAndRenew = %v published %v", errCode, published)
	}
	defer next.Release()
	store.RemoveTaskRow(7)
	next.ReadTaskRow(8)
	next.StageTaskRow(8, TaskRow{Owner: 3, Status: TaskRowQueued, Value: types.NewInt(1)})
	if errCode := next.Commit(); errCode != types.E_NONE {
		t.Fatalf("Commit after renewal = %v, want no conflict on row 7 read before the boundary", errCode)
	}
}

// A task-row read after renewal is validated as usual.
func TestTaskRowReadAfterRenewalConflicts(t *testing.T) {
	store := taskRowStore(t)
	store.PutTaskRow(7, TaskRow{Owner: 3, Status: TaskRowRunning})
	tx := store.BeginSnapshot(0)
	tx.StageTaskRow(8, TaskRow{Owner: 3, Status: TaskRowRunning})
	next, _, errCode := tx.CommitAndRenew()
	if errCode != types.E_NONE {
		t.Fatalf("CommitAndRenew = %v", errCode)
	}
	defer next.Release()
	next.ReadTaskRow(7)
	store.PutTaskRow(7, TaskRow{Owner: 3, Status: TaskRowKilled})
	next.StageTaskRow(8, TaskRow{Owner: 3, Status: TaskRowSuspended})
	if errCode := next.Commit(); errCode != types.E_INVARG || !next.ValidationFailed() {
		t.Fatalf("Commit = %v, want the row read after renewal to conflict", errCode)
	}
}

// The direct transaction publishes a staged row at once.
func TestTaskRowDirectStagePublishesNow(t *testing.T) {
	store := taskRowStore(t)
	published := recordTaskRows(store)
	store.PutTaskRow(7, TaskRow{Owner: 3, Status: TaskRowSuspended})
	direct := store.DirectTxn()
	direct.StageTaskRow(7, TaskRow{Owner: 3, Status: TaskRowKilled})
	if row, ok := store.TaskRow(7); !ok || row.Status != TaskRowKilled {
		t.Fatalf("live row = %+v, %v; want killed at once", row, ok)
	}
	if len(*published) != 1 || (*published)[0].Status != TaskRowKilled {
		t.Fatalf("published = %+v, want the killed row", *published)
	}
}

func TestRemoveTaskRow(t *testing.T) {
	store := taskRowStore(t)
	store.PutTaskRow(7, TaskRow{Owner: 3, Status: TaskRowRunning})
	store.RemoveTaskRow(7)
	if _, ok := store.TaskRow(7); ok {
		t.Fatal("row survived removal")
	}
	store.RemoveTaskRow(7) // removing a missing row is harmless
}

// Two independent property writers read each other's task row, then each
// finishes its own task and readies a third task on that same shard.
// Exactly one may commit, including both its rows and its property.
func TestTaskRowShardsRejectWriteSkew(t *testing.T) {
	s := atomicityFixture(t, 2)
	ids := [2]int64{taskRowShardCount - 1, taskRowShardCount}
	for _, id := range ids {
		s.PutTaskRow(id, TaskRow{Status: TaskRowRunning})
		s.PutTaskRow(id+taskRowShardCount, TaskRow{Status: TaskRowSuspended})
	}
	var txs [2]*StoreTxn
	for i, id := range ids {
		tx := s.BeginSnapshot(0)
		txs[i] = tx
		defer tx.Release()
		tx.ReadOwnTaskRow(id)
		tx.ReadTaskRow(ids[1-i])
		tx.StageTaskRow(id, TaskRow{By: id, Status: TaskRowFinished})
		tx.StageTaskRow(id+taskRowShardCount, TaskRow{By: id, Status: TaskRowQueued})
		mustSet(t, tx, types.ObjID(i), "n", 1)
	}
	start := make(chan struct{})
	done := make(chan types.ErrorCode, 2)
	for _, tx := range txs {
		go func() {
			<-start
			done <- tx.Commit()
		}()
	}
	close(start)
	a, b := <-done, <-done
	if (a != types.E_NONE || b != types.E_INVARG) && (b != types.E_NONE || a != types.E_INVARG) {
		t.Fatalf("expected one task-row conflict, got %v and %v", a, b)
	}
	for i, id := range ids {
		_, running := s.TaskRow(id)
		peer, ok := s.TaskRow(id + taskRowShardCount)
		n, ec := s.DirectTxn().PropertyValue(types.ObjID(i), "n")
		requireNone(t, "committed property", ec)
		if !ok || running != txs[i].ValidationFailed() ||
			running && (peer.Status != TaskRowSuspended || n.Int() != 0) ||
			!running && (peer.Status != TaskRowQueued || n.Int() != 1) {
			t.Fatalf("task %d running=%v peer=%+v property=%v", id, running, peer, n)
		}
	}
}

func TestTaskRowEnumerationCoversNewRowsAcrossShards(t *testing.T) {
	s := taskRowStore(t)
	end := s.DirectTxn().ObserveTaskQueue()
	var finishes []*StoreTxn
	for _, id := range []int64{taskRowShardCount - 1, taskRowShardCount} {
		s.PutTaskRow(id, TaskRow{Status: TaskRowRunning})
		tx := s.BeginSnapshot(0)
		defer tx.Release()
		tx.ReadOwnTaskRow(id)
		if _, ec := tx.PropertyValue(0, "scratch"); ec != types.E_NONE {
			t.Fatal(ec)
		}
		tx.StageTaskRow(id, TaskRow{By: id, Status: TaskRowFinished})
		finishes = append(finishes, tx)
	}
	end()
	mustSet(t, s.DirectTxn(), 0, "scratch", 2)
	for _, tx := range finishes {
		if ec := tx.Commit(); ec != types.E_INVARG || !tx.ValidationFailed() {
			t.Fatalf("observed task finished with stale input: %v", ec)
		}
	}
}

// A task that only learned who owns a live task keeps its work while that task
// suspends, wakes and runs on, and loses it when the task ends, is killed or
// changes hands.
func TestTaskOwnerRead(t *testing.T) {
	read := func(tx *StoreTxn) { tx.ReadTaskOwner(7) }
	for _, tc := range []struct {
		name string
		read func(*StoreTxn)
		next TaskRow
		lose bool
	}{
		{"suspended", read, TaskRow{Owner: 3, Status: TaskRowSuspended}, false},
		{"resumed", read, TaskRow{Owner: 3, Status: TaskRowQueued, By: 8}, false},
		{"finished", read, TaskRow{Owner: 3, Status: TaskRowFinished}, true},
		{"killed", read, TaskRow{Owner: 3, Status: TaskRowKilled}, true},
		{"other owner", read, TaskRow{Owner: 4, Status: TaskRowSuspended}, true},
		{"then whole row", func(tx *StoreTxn) { tx.ReadTaskOwner(7); tx.ReadTaskRow(7) }, TaskRow{Owner: 3, Status: TaskRowSuspended}, true},
		{"after whole row", func(tx *StoreTxn) { tx.ReadTaskRow(7); tx.ReadTaskOwner(7) }, TaskRow{Owner: 3, Status: TaskRowSuspended}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := taskRowStore(t)
			store.PutTaskRow(7, TaskRow{Owner: 3, Status: TaskRowRunning})
			tx := store.BeginSnapshot(0)
			defer tx.Release()
			if owner, live := tx.ReadTaskOwner(99); live {
				t.Fatalf("missing task owned by %v", owner)
			}
			tc.read(tx)
			mustSet(t, tx, 0, "scratch", 2)
			store.DirectTxn().StageTaskRow(7, tc.next)
			ec := tx.Commit()
			if tc.lose && (ec != types.E_INVARG || !tx.ValidationFailed()) || !tc.lose && ec != types.E_NONE {
				t.Fatalf("Commit = %v, want lost %v", ec, tc.lose)
			}
		})
	}
	t.Run("missing then started", func(t *testing.T) {
		store := taskRowStore(t)
		tx := store.BeginSnapshot(0)
		defer tx.Release()
		tx.ReadTaskOwner(7)
		mustSet(t, tx, 0, "scratch", 2)
		store.PutTaskRow(7, TaskRow{Owner: 3, Status: TaskRowRunning})
		if ec := tx.Commit(); ec != types.E_INVARG {
			t.Fatalf("Commit = %v, want a loss: the task exists now", ec)
		}
	})
}

// A reader that committed knowing a task was live orders that task's finish
// after itself, whichever row of the task it saw last.
func TestTaskOwnerReadFencesFinish(t *testing.T) {
	for _, reads := range []bool{false, true} {
		s := atomicityFixture(t, 2)
		s.PutTaskRow(7, TaskRow{Status: TaskRowRunning})
		reader := s.BeginSnapshot(0)
		defer reader.Release()
		if reads {
			reader.ReadTaskOwner(7)
		}
		// The task suspends and starts its next slice.
		s.DirectTxn().StageTaskRow(7, TaskRow{Status: TaskRowSuspended, By: 7})
		finisher := s.BeginSnapshot(0)
		defer finisher.Release()
		finisher.ReadOwnTaskRow(7)
		if _, ec := finisher.PropertyValue(0, "n"); ec != types.E_NONE {
			t.Fatal(ec)
		}
		mustSet(t, finisher, 1, "n", 1)
		finisher.StageTaskRow(7, TaskRow{By: 7, Status: TaskRowFinished})
		mustSet(t, reader, 0, "n", 2)
		requireNone(t, "reader", reader.Commit())
		if ec := finisher.Commit(); (ec != types.E_NONE) != reads {
			t.Fatalf("finish after a reader (read %v) = %v", reads, ec)
		}
	}
}
