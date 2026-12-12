package store

import (
	"strconv"
	"sync"

	"github.com/MongooseMoo/barn/internal/commitgate"
	"github.com/MongooseMoo/barn/types"
)

// TaskRowStatus is what MOO code in another task can see of a task's
// scheduling state.
type TaskRowStatus uint8

const (
	// TaskRowFinished is no row: the task completed or was never given one.
	TaskRowFinished TaskRowStatus = iota
	// TaskRowRunning is a live task resume() cannot reach: one running, a fork
	// waiting to start, or one waiting in read(), read_http() or exec().
	TaskRowRunning
	// TaskRowSuspended is a task waiting in suspend(); resume() readies it.
	TaskRowSuspended
	// TaskRowQueued is a task resume() readied that has not yet run; another
	// resume() replaces its Value.
	TaskRowQueued
	// TaskRowKilled is a task kill_task() killed.
	TaskRowKilled
)

// TaskRow is one task's row. Value is the pending resume value of a queued
// row, and By the task whose commit wrote it, the readier of a resume. Version
// is set by the store when the row is published.
type TaskRow struct {
	Owner   types.ObjID
	Status  TaskRowStatus
	Value   types.Value
	By      int64
	Version uint64
	// CoverageSession is the recording selected by resume(), or zero.
	CoverageSession uint64
}

// Live reports whether the row names a task kill_task() and resume() can find.
func (r TaskRow) Live() bool {
	return r.Status != TaskRowFinished && r.Status != TaskRowKilled
}

// PublishedTaskRow is a row as a commit published it; a finished row was
// removed.
type PublishedTaskRow struct {
	ID int64
	TaskRow
}

// taskRowTable holds every task's row. mu is a leaf lock: a commit takes it
// inside store.mu and commitMu and holds it from validating its task-row reads
// through publishing its task-row writes.
type taskRowTable struct {
	mu       sync.Mutex
	rows     map[int64]TaskRow
	version  uint64
	observer func([]PublishedTaskRow)
}

// SetTaskRowObserver installs the function told of each publication of task
// rows by a transaction, after the publishing commit has released its locks.
func (s *Store) SetTaskRowObserver(observer func([]PublishedTaskRow)) {
	s.tasks.mu.Lock()
	defer s.tasks.mu.Unlock()
	s.tasks.observer = observer
}

// TaskRow returns the published row of task id.
func (s *Store) TaskRow(id int64) (TaskRow, bool) {
	s.tasks.mu.Lock()
	defer s.tasks.mu.Unlock()
	row, ok := s.tasks.rows[id]
	return row, ok
}

// PutTaskRow publishes row as task id's row outside any transaction and
// returns its version. The runtime uses it for a task it registers.
func (s *Store) PutTaskRow(id int64, row TaskRow) uint64 {
	s.tasks.mu.Lock()
	defer s.tasks.mu.Unlock()
	return s.tasks.putLocked(id, row)
}

// RemoveTaskRow removes task id's row outside any transaction, for a task that
// finished without committing its end.
func (s *Store) RemoveTaskRow(id int64) {
	s.tasks.mu.Lock()
	defer s.tasks.mu.Unlock()
	delete(s.tasks.rows, id)
}

// putLocked publishes row at a new version, or removes it when finished.
func (t *taskRowTable) putLocked(id int64, row TaskRow) uint64 {
	if row.Status == TaskRowFinished {
		delete(t.rows, id)
		return 0
	}
	t.version++
	row.Version = t.version
	lazySet(&t.rows, id, row)
	return row.Version
}

func (s *Store) notifyTaskRows(published []PublishedTaskRow) {
	if len(published) == 0 {
		return
	}
	s.tasks.mu.Lock()
	observer := s.tasks.observer
	s.tasks.mu.Unlock()
	if observer != nil {
		observer(published)
	}
}

// ReadTaskRow returns task id's row as this transaction sees it: its own
// staged write, or its first observation of the published row. Direct
// transactions read the current row.
func (tx *StoreTxn) ReadTaskRow(id int64) (TaskRow, bool) {
	if tx.staged != nil {
		if row, staged := tx.staged.taskWrites[id]; staged {
			return row, row.Status != TaskRowFinished
		}
	}
	if tx.live() {
		return tx.store.TaskRow(id)
	}
	if tx.meta != nil {
		if row, marked := tx.meta.taskReads[id]; marked {
			return row, row.Status != TaskRowFinished
		}
	}
	row, ok := tx.store.TaskRow(id)
	lazySet(&tx.ensureMeta().taskReads, id, row)
	return row, ok
}

// StagedTaskRow returns the row this transaction has staged for task id, if
// any. Unlike ReadTaskRow it records no read, so a caller can consult its own
// pending kills without adding a commit conflict on every task it looks at.
func (tx *StoreTxn) StagedTaskRow(id int64) (TaskRow, bool) {
	if tx.staged == nil {
		return TaskRow{}, false
	}
	row, staged := tx.staged.taskWrites[id]
	return row, staged
}

// VisitStagedTaskRowValues visits the value of every task row this
// transaction has staged and not yet published. A resume() value waits there
// until the commit hands it to the resumed task, so it is a GC root of the
// transaction's owner. The owner goroutine must not be using the transaction
// meanwhile.
func (tx *StoreTxn) VisitStagedTaskRowValues(visit func(types.Value)) {
	if tx == nil || tx.staged == nil {
		return
	}
	for _, row := range tx.staged.taskWrites {
		visit(row.Value)
	}
}

// StageTaskRow writes task id's row at this transaction's commit. The direct
// transaction publishes it at once.
func (tx *StoreTxn) StageTaskRow(id int64, row TaskRow) {
	if tx.live() {
		s := tx.store
		s.tasks.mu.Lock()
		row.Version = s.tasks.putLocked(id, row)
		s.tasks.mu.Unlock()
		s.notifyTaskRows([]PublishedTaskRow{{ID: id, TaskRow: row}})
		return
	}
	lazySet(&tx.ensureStage().taskWrites, id, row)
}

// validateTaskReadsLocked checks every task-row read. The caller holds
// tasks.mu.
func (tx *StoreTxn) validateTaskReadsLocked(first *types.ErrorCode) {
	if tx.meta == nil {
		return
	}
	for id, read := range tx.meta.taskReads {
		if row := tx.store.tasks.rows[id]; row.Version != read.Version {
			tx.noteConflict(first, types.E_INVARG, ReadConflict{Kind: ConflictTask, ObjID: types.ObjNothing,
				Name: strconv.FormatInt(id, 10), Read: read.Version, Live: row.Version, Missing: row.Version == 0})
		}
	}
}

// publishTaskRowsLocked publishes the staged task rows. The caller holds
// tasks.mu.
func (tx *StoreTxn) publishTaskRowsLocked() []PublishedTaskRow {
	if tx.staged == nil || len(tx.staged.taskWrites) == 0 {
		return nil
	}
	published := make([]PublishedTaskRow, 0, len(tx.staged.taskWrites))
	for id, row := range tx.staged.taskWrites {
		row.Version = tx.store.tasks.putLocked(id, row)
		published = append(published, PublishedTaskRow{ID: id, TaskRow: row})
	}
	clear(tx.staged.taskWrites)
	return published
}

// commitTaskRowsOnly commits a transaction that publishes no object writes.
// Task-row writes are visible to other transactions, so validate both kinds
// of reads and hold the commit locks through task-row publication.
// A transaction without writes reaches this path only if mustValidateReads.
func (tx *StoreTxn) commitTaskRowsOnly() (published []PublishedTaskRow, errCode types.ErrorCode) {
	if !tx.gateExempt {
		var storage commitgate.Grant
		grant, err := tx.acquireSharedCommitGate(&storage)
		if err != nil {
			return nil, tx.markTerminal(types.E_INTRPT)
		}
		defer grant.Release()
	} else if tx.meta == nil || !tx.meta.exclusiveGrant.Owns(&tx.store.commitGate, commitgate.Exclusive) {
		panic("commit with released exclusive grant")
	}
	tx.validationFail = false
	if tx.meta != nil {
		tx.meta.conflicts = tx.meta.conflicts[:0]
	}
	s := tx.store
	shard := ptrShard(tx)
	s.mu.RLockShard(shard)
	defer s.mu.RUnlockShard(shard)
	s.commitMu.Lock()
	defer s.commitMu.Unlock()
	errCode = tx.validateReadsLocked()
	s.tasks.mu.Lock()
	defer s.tasks.mu.Unlock()
	tx.validateTaskReadsLocked(&errCode)
	if errCode != types.E_NONE {
		tx.lostValidation()
		return nil, errCode
	}
	tx.externalRead, tx.overlapsHold = false, false
	return tx.publishTaskRowsLocked(), types.E_NONE
}
