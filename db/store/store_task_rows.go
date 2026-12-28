package store

import (
	"maps"
	"math/bits"
	"slices"
	"strconv"
	"sync"

	"github.com/MongooseMoo/barn/internal/commitgate"
	"github.com/MongooseMoo/barn/internal/isolationprobe"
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
	// ownerOnly marks a read that told the reader only that the task is live
	// and who owns it (ReadTaskOwner).
	ownerOnly bool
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

// Most slices read and write just their own row. Keep that first row
// inline, including a read of a missing row (whose Version is zero).
type taskRowSet struct {
	first PublishedTaskRow
	have  bool
	more  map[int64]TaskRow
	order []int64 // the keys of more as they were first set: one slice's resumes take effect in turn
}

func (r *taskRowSet) set(id int64, row TaskRow) {
	if !r.have || r.first.ID == id {
		r.first, r.have = PublishedTaskRow{ID: id, TaskRow: row}, true
		return
	}
	if _, ok := r.more[id]; !ok {
		r.order = append(r.order, id)
	}
	lazySet(&r.more, id, row)
}

func (r *taskRowSet) get(id int64) (TaskRow, bool) {
	if r.have && r.first.ID == id {
		return r.first.TaskRow, true
	}
	row, ok := r.more[id]
	return row, ok
}

func (r *taskRowSet) all(yield func(int64, TaskRow) bool) {
	if r.have && !yield(r.first.ID, r.first.TaskRow) {
		return
	}
	for _, id := range r.order {
		if !yield(id, r.more[id]) {
			return
		}
	}
}

func (r taskRowSet) clone() taskRowSet {
	r.more, r.order = maps.Clone(r.more), slices.Clone(r.order)
	return r
}

// Keep validation metadata private to the table, outside the value read,
// staged and delivered to the scheduler.
type taskRowEntry struct {
	TaskRow
	publishedAt uint64 // object clock when this version became visible
	observed    bool
}

// One bit per shard allows a transaction to collect all its row locks
// without allocating or sorting a second set of task IDs.
const taskRowShardCount = 64

// Each commit holds the shards of every task it reads or writes from row
// validation through object and row publication. The common case is just
// the running task. Changing the observer requires every shard, reading
// it requires any one.
type taskRowTable struct {
	shards         [taskRowShardCount]taskRowShard
	observer       func([]PublishedTaskRow)
	schedulingOnly bool
}

// Versions only order changes to the same task ID. Keep the counter and
// queue enumeration watermark together even when all rows are deleted.
type taskRowShard struct {
	mu                sync.Mutex
	rows              map[int64]taskRowEntry
	version           uint64
	enumerating       int
	enumeratedThrough uint64
}

func taskShardIndex(id int64) uint64 {
	return uint64(id) % taskRowShardCount
}

func (t *taskRowTable) shard(id int64) *taskRowShard {
	return &t.shards[taskShardIndex(id)]
}

func (r *taskRowSet) shardMask() uint64 {
	if !r.have {
		return 0
	}
	mask := uint64(1) << taskShardIndex(r.first.ID)
	if r.more == nil {
		return mask
	}
	for id := range r.more {
		mask |= 1 << taskShardIndex(id)
	}
	return mask
}

// The same shard can appear in both sets, or for multiple task IDs.
// Take the union in increasing order and release in reverse order.
func (t *taskRowTable) lock(mask uint64) {
	for mask != 0 {
		t.shards[bits.TrailingZeros64(mask)].mu.Lock()
		mask &= mask - 1
	}
}

func (t *taskRowTable) unlock(mask uint64) {
	for mask != 0 {
		i := bits.Len64(mask) - 1
		t.shards[i].mu.Unlock()
		mask &^= 1 << i
	}
}

func (tx *StoreTxn) lockTaskRows() uint64 {
	mask := tx.taskReads.shardMask() | tx.taskWrites.shardMask()
	tx.store.tasks.lock(mask)
	return mask
}

// SetTaskRowObserver installs the function told of each publication of task
// rows by a transaction, after the publishing commit has released its locks.
func (s *Store) SetTaskRowObserver(observer func([]PublishedTaskRow)) {
	s.setTaskRowObserver(observer, false)
}

// SetTaskSchedulingObserver omits finished rows, which have no scheduler
// transition. A full observer can still record every commit, including ends.
func (s *Store) SetTaskSchedulingObserver(observer func([]PublishedTaskRow)) {
	s.setTaskRowObserver(observer, true)
}

func (s *Store) setTaskRowObserver(observer func([]PublishedTaskRow), schedulingOnly bool) {
	s.tasks.lock(^uint64(0))
	defer s.tasks.unlock(^uint64(0))
	s.tasks.observer = observer
	s.tasks.schedulingOnly = schedulingOnly
}

// TaskRow returns the published row of task id.
func (s *Store) TaskRow(id int64) (TaskRow, bool) {
	return s.taskRow(id, false)
}

func (s *Store) taskRow(id int64, own bool) (TaskRow, bool) {
	shard := s.tasks.shard(id)
	shard.mu.Lock()
	defer shard.mu.Unlock()
	row, ok := shard.rows[id]
	if ok && !own && !row.observed {
		row.observed = true
		shard.rows[id] = row
	}
	return row.TaskRow, ok
}

// ObserveTaskQueue brackets a scheduler enumeration. The scheduler can
// expose tasks without reading their rows. Conservatively cover all rows
// during the scan, including rows added mid-scan, without taking row locks
// across scheduler locks or adding every task to the caller's read set.
// Defer the returned function until the enumeration is done.
func (tx *StoreTxn) ObserveTaskQueue() func() {
	if tx == nil || tx.store == nil {
		return func() {}
	}
	t := &tx.store.tasks
	// Each shard covers the whole scan. We never need all locks at once.
	for i := range t.shards {
		shard := &t.shards[i]
		shard.mu.Lock()
		shard.enumerating++
		shard.mu.Unlock()
	}
	return func() {
		for i := range t.shards {
			shard := &t.shards[i]
			shard.mu.Lock()
			shard.enumerating--
			shard.enumeratedThrough = shard.version
			shard.mu.Unlock()
		}
	}
}

// PutTaskRow publishes row as task id's row outside any transaction and
// returns its version. The runtime uses it for a task it registers.
func (s *Store) PutTaskRow(id int64, row TaskRow) uint64 {
	shard := s.tasks.shard(id)
	shard.mu.Lock()
	defer shard.mu.Unlock()
	row.Version = shard.putLocked(id, row, s.clock.Load())
	s.recordTaskRow(id, row)
	return row.Version
}

// RemoveTaskRow removes task id's row outside any transaction, for a task that
// finished without committing its end.
func (s *Store) RemoveTaskRow(id int64) {
	shard := s.tasks.shard(id)
	shard.mu.Lock()
	defer shard.mu.Unlock()
	if _, ok := shard.rows[id]; ok {
		delete(shard.rows, id)
		s.recordTaskRow(id, TaskRow{Status: TaskRowFinished})
	}
}

// putLocked publishes row at a new version, or removes it when finished.
func (t *taskRowShard) putLocked(id int64, row TaskRow, clock uint64) uint64 {
	if row.Status == TaskRowFinished {
		delete(t.rows, id)
		return 0
	}
	t.version++
	row.Version = t.version
	lazySet(&t.rows, id, taskRowEntry{TaskRow: row, publishedAt: clock})
	return row.Version
}

// Capture the observer under the publication lock, invoke it after unlock.
type taskRowPublication struct {
	observer func([]PublishedTaskRow)
	rows     []PublishedTaskRow
	recorded []PublishedTaskRow // every row, for the change recorder
}

func (p *taskRowPublication) notify() {
	if len(p.rows) > 0 {
		p.observer(p.rows)
	}
}

// ReadTaskRow returns task id's row as this transaction sees it: its own
// staged write, or its first observation of the published row. Direct
// transactions read the current row.
func (tx *StoreTxn) ReadTaskRow(id int64) (TaskRow, bool) {
	return tx.readTaskRow(id, false)
}

// ReadOwnTaskRow is for the runtime starting the named task's own slice.
// Its read must still detect kills and resumes, but it isn't an observer
// that can order a different transaction before this task's finish.
func (tx *StoreTxn) ReadOwnTaskRow(id int64) (TaskRow, bool) {
	return tx.readTaskRow(id, true)
}

// ReadTaskOwner returns the owner of task id if it is live. Unlike ReadTaskRow
// it depends on nothing else, so the task may suspend, wake and run on without
// the caller losing its work.
func (tx *StoreTxn) ReadTaskOwner(id int64) (types.ObjID, bool) {
	_, staged := tx.taskWrites.get(id)
	_, marked := tx.taskReads.get(id)
	row, _ := tx.readTaskRow(id, false)
	if !staged && !marked && !tx.live() && row.Live() {
		row.ownerOnly = true
		tx.taskReads.set(id, row)
	}
	return row.Owner, row.Live()
}

func (tx *StoreTxn) readTaskRow(id int64, own bool) (TaskRow, bool) {
	if row, staged := tx.taskWrites.get(id); staged {
		return row, row.Status != TaskRowFinished
	}
	if tx.live() {
		return tx.store.taskRow(id, own)
	}
	if row, marked := tx.taskReads.get(id); marked {
		if row.ownerOnly {
			// This read returns the whole row, so it depends on all of it.
			row.ownerOnly = false
			tx.taskReads.set(id, row)
		}
		return row, row.Status != TaskRowFinished
	}
	row, ok := tx.store.taskRow(id, own)
	tx.taskReads.set(id, row)
	if tx.diag != nil {
		tx.resourceAccess(ConflictTask, types.ObjNothing, strconv.FormatInt(id, 10), false)
	}
	return row, ok
}

// StagedTaskRow returns the row this transaction has staged for task id, if
// any. Unlike ReadTaskRow it records no read, so a caller can consult its own
// pending kills without adding a commit conflict on every task it looks at.
func (tx *StoreTxn) StagedTaskRow(id int64) (TaskRow, bool) {
	return tx.taskWrites.get(id)
}

// VisitStagedTaskEnds visits the tasks this transaction has staged an end for.
// Like StagedTaskRow it records no read.
func (tx *StoreTxn) VisitStagedTaskEnds(visit func(id int64)) {
	if tx == nil {
		return
	}
	for id, row := range tx.taskWrites.all {
		if !row.Live() {
			visit(id)
		}
	}
}

// VisitStagedResumes visits the tasks this transaction has staged a resume of,
// in the order they were resumed. Like StagedTaskRow it records no read.
func (tx *StoreTxn) VisitStagedResumes(visit func(id int64)) {
	if tx == nil {
		return
	}
	for id, row := range tx.taskWrites.all {
		if row.Status == TaskRowQueued {
			visit(id)
		}
	}
}

// VisitStagedTaskRowValues visits the value of every task row this
// transaction has staged and not yet published. A resume() value waits there
// until the commit hands it to the resumed task, so it is a GC root of the
// transaction's owner. The owner goroutine must not be using the transaction
// meanwhile.
func (tx *StoreTxn) VisitStagedTaskRowValues(visit func(types.Value)) {
	if tx == nil || !tx.taskWrites.have {
		return
	}
	for _, row := range tx.taskWrites.all {
		visit(row.Value)
	}
}

// StageTaskRow writes task id's row at this transaction's commit. The direct
// transaction publishes it at once.
func (tx *StoreTxn) StageTaskRow(id int64, row TaskRow) {
	if tx.live() {
		s := tx.store
		shard := s.tasks.shard(id)
		shard.mu.Lock()
		row.Version = shard.putLocked(id, row, s.clock.Load())
		s.recordTaskRow(id, row)
		observer := s.tasks.observer
		notify := observer != nil && (!s.tasks.schedulingOnly || row.Status != TaskRowFinished)
		shard.mu.Unlock()
		if notify {
			observer([]PublishedTaskRow{{ID: id, TaskRow: row}})
		}
		return
	}
	tx.taskWrites.set(id, row)
	if tx.diag != nil {
		tx.resourceAccess(ConflictTask, types.ObjNothing, strconv.FormatInt(id, 10), true)
	}
}

// validateTaskReadsLocked checks every task-row read under its shard lock.
func (tx *StoreTxn) validateTaskReadsLocked(first *types.ErrorCode) {
	for id, read := range tx.taskReads.all {
		shard := tx.store.tasks.shard(id)
		if row := shard.rows[id]; row.Version != read.Version {
			if read.ownerOnly && row.Live() && row.Owner == read.Owner {
				// The reader now also saw this version's task alive, so that
				// task's finish cannot be ordered before it
				// (unobservedRowLocked).
				if !row.observed {
					row.observed = true
					shard.rows[id] = row
				}
				continue
			}
			tx.noteConflict(first, types.E_INVARG, ReadConflict{Kind: ConflictTask, ObjID: types.ObjNothing,
				Name: strconv.FormatInt(id, 10), Read: read.Version, Live: row.Version, Missing: row.Version == 0})
		}
	}
}

// publishTaskRowsLocked publishes the staged task rows under their shard locks.
func (tx *StoreTxn) publishTaskRowsLocked() (published taskRowPublication) {
	if !tx.taskWrites.have {
		return published
	}
	table := &tx.store.tasks
	published.observer = table.observer
	recording := tx.store.recording()
	for id, row := range tx.taskWrites.all {
		row.Version = table.shard(id).putLocked(id, row, tx.store.clock.Load())
		if tx.diag != nil {
			tx.publishedResource(resource{kind: ConflictTask, obj: types.ObjNothing, name: strconv.FormatInt(id, 10)}, row.Version)
		}
		if recording {
			published.recorded = append(published.recorded, PublishedTaskRow{ID: id, TaskRow: row})
		}
		if published.observer != nil && (!table.schedulingOnly || row.Status != TaskRowFinished) {
			if published.rows == nil {
				published.rows = make([]PublishedTaskRow, 0, 1+len(tx.taskWrites.more))
			}
			published.rows = append(published.rows, PublishedTaskRow{ID: id, TaskRow: row})
		}
	}
	tx.taskWrites = taskRowSet{}
	return published
}

// ownSliceEnd reports a single task finishing or suspending itself with no other row
// dependencies. Exclude reads that an unchanged store clock cannot validate.
func (tx *StoreTxn) ownSliceEnd() bool {
	if tx.gateExempt || tx.externalRead || tx.diag != nil || len(tx.waifs) != 0 || len(tx.mapKeys) != 0 ||
		tx.hasRecycledReads() || !tx.singleSnapshot() {
		return false
	}
	reads, writes := &tx.taskReads, &tx.taskWrites
	return reads.have && writes.have && len(reads.more) == 0 && len(writes.more) == 0 &&
		reads.first.Live() && reads.first.ID == writes.first.ID &&
		writes.first.By == writes.first.ID &&
		(writes.first.Status == TaskRowFinished || writes.first.Status == TaskRowSuspended)
}

// An unobserved finish or repeated yield can serialize at its snapshot.
// The row must have existed then (a resume may have published it together
// with object writes). No observer can order it after that snapshot, and
// its shard excludes new observations until commit. Row validation still
// checks for a kill, replacement or removal.
func (tx *StoreTxn) unobservedRowLocked() bool {
	t := tx.store.tasks.shard(tx.taskReads.first.ID)
	row := t.rows[tx.taskReads.first.ID]
	return !row.observed && t.enumerating == 0 && row.Version > t.enumeratedThrough &&
		row.publishedAt <= tx.readTS
}

// A repeated yield changes no visible state if nobody observed the old stack
// and the exact row is still current. A full observer needs every publication.
func (tx *StoreTxn) repeatedYieldLocked(shard *taskRowShard) bool {
	t := &tx.store.tasks
	if t.observer != nil && !t.schedulingOnly {
		return false
	}
	read, write := tx.taskReads.first, tx.taskWrites.first
	write.Version = read.Version
	return read == write && shard.rows[read.ID].Version == read.Version && tx.unobservedRowLocked()
}

// commitTaskRowsOnly commits a transaction that publishes no object writes.
// Task-row writes are visible to other transactions, so validate both kinds
// of reads and hold the commit locks through task-row publication.
// A transaction without writes reaches this path only if mustValidateReads.
func (tx *StoreTxn) commitTaskRowsOnly() (published taskRowPublication, errCode types.ErrorCode) {
	s := tx.store
	// A writer that observed any task row must hold its shard from row
	// validation through clock publication. With that lock held, an unchanged
	// clock orders this finish before any in-flight object-only publication.
	// A later exclusive owner also has to take the shard to observe the row.
	if tx.ownSliceEnd() && tx.commitContextOrBackground().Err() == nil {
		shard := s.tasks.shard(tx.taskReads.first.ID)
		shard.mu.Lock()
		finish := tx.taskWrites.first.Status == TaskRowFinished
		repeated := !finish && tx.repeatedYieldLocked(shard)
		if s.commitGate.ExclusiveGeneration()&1 == 0 &&
			(repeated || !tx.readOnlyMode && s.clock.Load() == tx.readTS || finish && tx.unobservedRowLocked() ||
				tx.readOnlyMode && isolationprobe.Fault("readonly-skip-observed-retry")) {
			defer shard.mu.Unlock()
			tx.validationFail = false
			if tx.meta != nil {
				tx.meta.conflicts = tx.meta.conflicts[:0]
			}
			if repeated {
				// The row stays, but the stack it stands for has moved on.
				id := tx.taskReads.first.ID
				if s.recording() {
					c := &Change{Tasks: []PublishedTaskRow{{ID: id, TaskRow: shard.rows[id].TaskRow}}}
					tx.addStagedTo(c)
					s.record(c)
				}
				tx.taskWrites = taskRowSet{}
				tx.externalRead, tx.overlapsHold = false, false
				return taskRowPublication{}, types.E_NONE
			}
			return tx.commitValidatedTaskRowsLocked(types.E_NONE)
		}
		shard.mu.Unlock()
	}
	if tx.RequireReadTracking() {
		return published, types.E_INVARG
	}
	if !tx.gateExempt {
		var storage commitgate.Grant
		grant, err := tx.acquireSharedCommitGate(&storage)
		if err != nil {
			return published, tx.markTerminal(types.E_INTRPT)
		}
		defer grant.Release()
	} else if tx.meta == nil || !tx.meta.exclusiveGrant.Owns(&tx.store.commitGate, commitgate.Exclusive) {
		panic("commit with released exclusive grant")
	}
	tx.validationFail = false
	if tx.meta != nil {
		tx.meta.conflicts = tx.meta.conflicts[:0]
	}
	shard := ptrShard(tx)
	s.mu.RLockShard(shard)
	defer s.mu.RUnlockShard(shard)
	s.commitMu.Lock()
	defer s.commitMu.Unlock()
	errCode = tx.validateReadsLocked()
	mask := tx.lockTaskRows()
	defer s.tasks.unlock(mask)
	return tx.commitValidatedTaskRowsLocked(errCode)
}

func (tx *StoreTxn) commitValidatedTaskRowsLocked(errCode types.ErrorCode) (taskRowPublication, types.ErrorCode) {
	tx.validateTaskReadsLocked(&errCode)
	if errCode != types.E_NONE {
		tx.lostValidation()
		return taskRowPublication{}, errCode
	}
	tx.externalRead, tx.overlapsHold = false, false
	published := tx.publishTaskRowsLocked()
	if published.recorded != nil {
		c := &Change{Tasks: published.recorded}
		tx.addStagedTo(c)
		tx.store.record(c)
	}
	return published, types.E_NONE
}
