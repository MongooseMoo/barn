package engine

import (
	"time"

	"github.com/MongooseMoo/barn/db/commitlog"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
	"github.com/MongooseMoo/barn/vm"
)

// The commit that stops a task, or creates one, carries the form in which a
// recovery starts it again (commitlog.SavedTask). Between two such commits a
// crash takes the task back to the first, with everything else.

// stageSuspended saves t as the slice that ends with txn leaves it. The VM is
// not yet the task's own.
func (s *Runtime) stageSuspended(t *Task, txn *dbstore.StoreTxn, machine *vm.VM) {
	if !s.store.Recording() {
		return
	}
	t.Mu.RLock()
	snapshot := t.PersistenceSnapshotLocked()
	t.Mu.RUnlock()
	snapshot.VM = machine.PersistenceVMSnapshot()
	if snapshot.State != task.TaskSuspended {
		// It only yielded, or what it waits for is here already.
		snapshot.State, snapshot.StartTime = task.TaskQueued, time.Now()
	}
	stageSaved(txn, &snapshot)
}

// stageInterrupted saves t inside a builtin that is about to change something
// outside the world. A recovery cannot tell whether it did, so the call then
// ends with E_INTRPT, as one interrupted by a restart does in Toast.
func (s *Runtime) stageInterrupted(t *Task, txn *dbstore.StoreTxn, machine *vm.VM) {
	if !s.store.Recording() {
		return
	}
	t.Mu.RLock()
	snapshot := t.PersistenceSnapshotLocked()
	t.Mu.RUnlock()
	snapshot.VM = machine.CallSnapshot()
	snapshot.State, snapshot.StartTime = task.TaskSuspended, time.Unix(0, 0)
	snapshot.WakeValue = types.NewErr(types.E_INTRPT)
	stageSaved(txn, &snapshot)
}

// stageForked saves a task its parent's slice has just forked.
func (s *Runtime) stageForked(t *Task, txn *dbstore.StoreTxn) {
	if s.store.Recording() {
		snapshot := t.PersistenceSnapshot()
		stageSaved(txn, &snapshot)
	}
}

func stageSaved(txn *dbstore.StoreTxn, snapshot *task.Snapshot) {
	txn.StageTaskState(snapshot.ID, commitlog.SavedTask{Snapshot: snapshot, Order: snapshot.StartTime.UnixNano()})
}
