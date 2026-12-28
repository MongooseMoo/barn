package store

import (
	"github.com/MongooseMoo/barn/internal/changecheck"
	"github.com/MongooseMoo/barn/types"
)

// Change is one finished change to saved state. The recorder gets it from the
// goroutine that made it, before the locks that excluded conflicting changes
// are released, so records of concurrent commits can arrive out of clock order.
// Images are immutable; the recorder may keep them but must not call the store
// or block.
type Change struct {
	// Clock is the store clock after the change. Steps is how many clock values
	// ending at Clock the change took: every value belongs to exactly one
	// change, so a value no change took is a change nobody recorded. A change
	// that does not move the clock has no steps and follows Clock.
	Clock, Steps uint64
	// Hold numbers the exclusive commit-gate hold the change was made under,
	// or is zero. A task's changes under one hold are one unit.
	Hold    uint64
	Objects []ChangedObject
	Waifs   []ChangedWaif
	Tasks   []PublishedTaskRow
	States  []TaskState // of tasks whose row the change published
	// Recycled are WAIFs whose :recycle verb the change is part of.
	Recycled []types.Value
	// MaxObject is max_object() after the change, or nil when it cannot have
	// moved.
	MaxObject    *types.ObjID
	Pending      *[]types.Value      // the values a stopped server left for finalization
	Finalization *FinalizationChange // the running server's own queue of them
	Connection   *ConnectionChange
}

// ChangedObject is an object's new image. It is nil for an anonymous object
// that is gone; a numbered one leaves a recycled image.
type ChangedObject struct {
	ID    types.ObjID
	Image *Object
}

// ChangedWaif is a WAIF's new image.
type ChangedWaif struct {
	Value types.Value
	Image *types.WaifImage
}

// TaskState is a task as it can be saved at the end of the slice that made the
// change. The runtime makes it and the recorder's owner reads it.
type TaskState struct {
	ID    int64
	Saved any
}

// FinalizationChange says which values wait for their :recycle verb. Values
// queue in batches; a settled batch, and every one before it, is done.
type FinalizationChange struct {
	Batch   uint64
	Settled bool
	Waifs   []types.Value
	// AnonymousFrom asks for a sweep of the unreachable anonymous objects from
	// this identity up. ObjNothing asks for none.
	AnonymousFrom types.ObjID
}

// ConnectionChange is one connection as a checkpoint would save it now.
type ConnectionChange struct {
	ID               int64
	Player, Listener types.ObjID
	Closed           bool
}

// heldChange collects what the holder of store.mu.Lock does. The lock's
// release hands it to the recorder: coarse writers edit an image after
// installing it, and an operation has several exits.
type heldChange struct {
	steps     uint64
	objects   map[types.ObjID]struct{}
	waifs     []ChangedWaif
	maxObject bool
	pending   bool
}

// SetChangeRecorder installs the function told of every change to saved state.
// It returns a clock value: a change is recorded unless its value is at most
// that. No commit may be under way.
func (s *Store) SetChangeRecorder(record func(*Change)) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if record == nil {
		s.recorder.Store(nil)
	} else {
		s.recorder.Store(&record)
	}
	s.setHeldLocked()
	return s.clock.Load()
}

// setHeldLocked collects coarse changes while anything wants them.
func (s *Store) setHeldLocked() {
	if !s.recording() {
		s.held, s.mu.beforeUnlock = nil, nil
	} else if s.held == nil {
		s.held = &heldChange{objects: make(map[types.ObjID]struct{})}
		s.mu.beforeUnlock = s.recordHeldChange
	}
}

// Recording reports whether anything is told of changes, and so whether a task's
// saved form is worth making.
func (s *Store) Recording() bool { return s.recorder.Load() != nil }

func (s *Store) recording() bool {
	return s.recorder.Load() != nil || changecheck.Enabled && s.checker != nil
}

// record stamps and delivers c. The caller made its change visible and still
// excludes a later change of the same state.
func (s *Store) record(c *Change) {
	if c.Clock == 0 {
		c.Clock = s.clock.Load()
	}
	if s.commitGate.ExclusiveGeneration()&1 == 1 {
		c.Hold = s.exclusiveGrantSeq.Load()
	}
	if changecheck.Enabled && s.checker != nil {
		s.checker.record(c)
	}
	if record := s.recorder.Load(); record != nil {
		(*record)(c)
	}
}

func (s *Store) recordHeldChange() {
	h := s.held
	if h.steps != 0 || len(h.objects) != 0 || len(h.waifs) != 0 || h.maxObject || h.pending {
		c := &Change{Clock: s.clock.Load(), Steps: h.steps, Waifs: h.waifs}
		for id := range h.objects {
			c.Objects = append(c.Objects, ChangedObject{ID: id, Image: s.loadImage(id)})
		}
		if h.maxObject || len(c.Objects) != 0 {
			id := s.maxObjectID()
			c.MaxObject = &id
		}
		if h.pending {
			values := cloneValues(s.pendingFinalizations)
			c.Pending = &values
		}
		clear(h.objects)
		*h = heldChange{objects: h.objects}
		s.record(c)
	}
	if changecheck.Enabled {
		s.checkChangesLocked()
	}
}

// The note methods require store.mu.Lock.
func (s *Store) noteObjectChanged(id types.ObjID) {
	if s.held != nil {
		s.held.objects[id] = struct{}{}
	}
}

func (s *Store) noteMaxObjectChanged() {
	if s.held != nil {
		s.held.maxObject = true
	}
}

func (s *Store) notePendingChanged() {
	if s.held != nil {
		s.held.pending = true
	}
}

// recordObjects adds the images ws published, those of objects no write was
// staged on included. A create excludes every other change of max_object().
func (s *Store) recordObjects(c *Change, ws *writeSet) {
	for i := range ws.entries {
		w := &ws.entries[i]
		if w.old != nil || w.created != nil {
			c.Objects = append(c.Objects, ChangedObject{ID: w.id, Image: w.img})
		}
		if w.created != nil {
			id := s.maxObjectID()
			c.MaxObject = &id
		}
	}
	for id, joined := range ws.joined {
		c.Objects = append(c.Objects, ChangedObject{ID: id, Image: joined.img})
	}
}

// recordPublished delivers the change publishStagedLocked prepared, with the
// task rows the same commit published.
func (s *Store) recordPublished(ws *writeSet, rows []PublishedTaskRow, tx *StoreTxn) {
	if c := ws.change; c != nil {
		c.Tasks = rows
		if tx != nil {
			tx.addStagedTo(c)
		}
		s.record(c)
	}
}

// recordTaskRow records a row change. The caller holds the row's shard, which
// orders the records of one task.
func (s *Store) recordTaskRow(id int64, row TaskRow) {
	if s.recording() {
		s.record(&Change{Tasks: []PublishedTaskRow{{ID: id, TaskRow: row}}})
	}
}

// StageTaskState makes saved what a recovery restores the task from, if the
// transaction commits.
func (tx *StoreTxn) StageTaskState(id int64, saved any) {
	tx.taskStates = append(tx.taskStates, TaskState{ID: id, Saved: saved})
	if tx.live() {
		tx.RecordStaged()
	}
}

// StageRecycled says that the transaction is the first slice of waif's :recycle
// verb, which must not run again once it commits.
func (tx *StoreTxn) StageRecycled(waif types.Value) {
	if tx.store.Recording() {
		tx.recycled = append(tx.recycled, waif)
	}
}

// addStagedTo moves what only a recorder is told of to c.
func (tx *StoreTxn) addStagedTo(c *Change) {
	c.States, c.Recycled = tx.taskStates, tx.recycled
	tx.taskStates, tx.recycled = nil, nil
}

// RecordStaged records what was staged for the recorder in a transaction that
// published nothing. Tasks killed since are left as they are.
func (tx *StoreTxn) RecordStaged() {
	for _, state := range tx.taskStates {
		shard := tx.store.tasks.shard(state.ID)
		shard.mu.Lock()
		if row, ok := shard.rows[state.ID]; tx.store.recording() && ok && row.Live() {
			tx.store.record(&Change{States: []TaskState{state}})
		}
		shard.mu.Unlock()
	}
	if tx.recycled != nil && tx.store.recording() {
		tx.store.record(&Change{Recycled: tx.recycled})
	}
	tx.taskStates, tx.recycled = nil, nil
}

// RecordFinalization records a change to the runtime's queue of values that
// wait for their :recycle verb. The caller holds the queue's lock.
func (s *Store) RecordFinalization(f FinalizationChange) {
	if s.recording() {
		s.record(&Change{Finalization: &f})
	}
}

// RecordConnection records a connection that opened, changed player or closed.
func (s *Store) RecordConnection(conn ConnectionChange) {
	if s.recording() {
		s.record(&Change{Connection: &conn})
	}
}

func (c *Change) recordWaif(image *waifTxnImage) {
	if c != nil {
		c.Waifs = append(c.Waifs, ChangedWaif{Value: image.value, Image: image.base})
	}
}
