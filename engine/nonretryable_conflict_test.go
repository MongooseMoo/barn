package engine

import (
	"context"
	"runtime/debug"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// Issue #296: conflict retries must restore fresh, forked and resumed tasks
// instead of surfacing a frameless E_INVARG. A yielded VM restores only the
// current slice; earlier committed slices are never replayed.

func newConflictTestStore(t *testing.T) *dbstore.Store {
	t.Helper()
	store := dbstore.NewStore()
	root := dbstore.NewObjectBuilder(0)
	root.SetName("Root")
	root.SetOwner(0)
	root.SetFlags(dbstore.FlagRead | dbstore.FlagWrite | dbstore.FlagWizard | dbstore.FlagProgrammer)
	root.SetProperty("v", dbstore.NewProperty(types.NewInt(0), 0, dbstore.PropRead|dbstore.PropWrite, false, true))
	if err := store.Add(root.Build()); err != nil {
		t.Fatalf("store.Add failed: %v", err)
	}
	return store
}

func readRootV(t *testing.T, store *dbstore.Store) int64 {
	t.Helper()
	value, errCode := store.DirectTxn().PropertyValue(0, "v")
	if errCode != types.E_NONE {
		t.Fatalf("PropertyValue(#0.v) failed: %s", errCode)
	}
	return value.Int()
}

// competingWriter is an ordinary commit-based writer racing the task under test.
// start_competitor() snapshots #0.v, stages v+100 and commits on another
// goroutine. With the slice gated, that commit parks on the gate until the slice
// commits (so the builtin's wait times out and the competitor later loses);
// without the gate it publishes within microseconds and the slice's own read of
// #0.v is stale at commit time, deterministically.
type competingWriter struct {
	done    chan struct{}
	result  types.ErrorCode
	started atomic.Bool
}

func competingWriterDescriptor(store *dbstore.Store) (builtins.Descriptor, *competingWriter) {
	c := &competingWriter{done: make(chan struct{})}
	var callback builtins.BuiltinFunc = func(ctx *builtins.Execution, args []types.Value) types.Result {
		if c.started.Swap(true) {
			return types.Ok(types.NewInt(0))
		}
		tx := store.BeginSnapshot(0)
		cur, errCode := tx.PropertyValue(0, "v")
		if errCode != types.E_NONE {
			return types.Err(errCode)
		}
		if errCode := tx.SetPropertyValue(0, "v", types.NewInt(cur.Int()+100)); errCode != types.E_NONE {
			return types.Err(errCode)
		}
		go func() {
			defer tx.Release()
			c.result = tx.Commit()
			close(c.done)
		}()
		select {
		case <-c.done:
		case <-time.After(200 * time.Millisecond):
		}
		return types.Ok(types.NewInt(0))
	}
	return testBuiltinSlot("start_competitor", 0, 0, []int64{}, &callback), c
}

func (c *competingWriter) wait(t *testing.T) types.ErrorCode {
	t.Helper()
	select {
	case <-c.done:
		return c.result
	case <-time.After(5 * time.Second):
		t.Fatal("competing commit never finished: the commit gate was not released")
		return types.E_NONE
	}
}

func findForkedChild(s *Runtime, owner types.ObjID) *Task {
	for _, candidate := range s.taskManager.Snapshot() {
		if candidate != nil && candidate.IsForked && candidate.Owner == owner {
			return candidate
		}
	}
	return nil
}

func runUntilTerminal(t *testing.T, s *Runtime, target *Task) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if state := target.GetState(); state == task.TaskCompleted || state == task.TaskKilled {
			return
		}
		s.ProcessReadyTasks()
	}
	t.Fatalf("task %d did not finish: state %v", target.ID, target.GetState())
}

// A forked task's first run that loses validation is re-run from the fork
// statement instead of failing with E_INVARG: its VM is a pure function of the
// fork record, so nothing distinguishes it from a fresh task.
func TestForkedFirstRunRetriesLostCommit(t *testing.T) {
	store := newConflictTestStore(t)
	var conflictOnce builtins.BuiltinFunc
	s := newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{}, 1, testBuiltinSlot("conflict_once", 1, 1, []int64{int64(types.TYPE_INT)}, &conflictOnce))
	defer s.Stop()

	conflictCalls := 0
	var delayed []*Task
	conflictOnce = func(ctx *builtins.Execution, args []types.Value) types.Result {
		delayed = append(delayed, s.GetTask(args[0].Int()))
		conflictCalls++
		if conflictCalls == 1 {
			// Another task's commit lands after this slice's snapshot. Deliberately
			// not a live mutation: this is a retryable conflict.
			if errCode := store.DirectTxn().SetPropertyValue(0, "v", types.NewInt(50)); errCode != types.E_NONE {
				return types.Err(errCode)
			}
		}
		return types.Ok(types.NewInt(0))
	}

	owner := types.ObjID(7801)
	ticks, seconds := foregroundTaskLimits(nil)
	parent := NewTaskFull(3101, owner, compileTestProgram(t, s.registry, `
fork (0)
  before = #0.v;
  fork future (60)
    return 2;
  endfork
  conflict_once(future);
  #0.v = before + 1;
endfork
return 0;
`), ticks, seconds)
	makeTestWizard(parent.Context, store)
	defer removeTasksForOwner(s, owner)

	if err := s.runTask(parent); err != nil {
		t.Fatalf("runTask(parent) failed: %v", err)
	}
	child := findForkedChild(s, owner)
	if child == nil {
		t.Fatal("fork did not create a child task")
	}
	runUntilTerminal(t, s, child)

	if child.GetState() != task.TaskCompleted || child.Result.Flow == types.FlowException {
		t.Fatalf("forked child = state %v flow %v err %v, want completed without exception", child.GetState(), child.Result.Flow, child.Result.Error)
	}
	if conflictCalls != 2 {
		t.Fatalf("fork body executions = %d, want 2 (one lost commit, one retry)", conflictCalls)
	}
	if got := store.CommitRetries(); got != 1 {
		t.Fatalf("commit retries = %d, want 1", got)
	}
	if got := readRootV(t, store); got != 51 {
		t.Fatalf("#0.v = %d, want 51 (retry read the competing write)", got)
	}
	if len(delayed) != 2 || delayed[0] == nil || delayed[1] == nil {
		t.Fatalf("observed delayed forks = %v, want one in each attempt", delayed)
	}
	if s.GetTask(delayed[0].ID) != nil || delayed[0].waiting.Load() != nil {
		t.Fatal("the failed attempt retained its delayed fork")
	}
	if _, exists := store.TaskRow(delayed[0].ID); exists {
		t.Fatal("the failed attempt published its delayed fork")
	}
	if _, exists := store.TaskRow(delayed[1].ID); !exists {
		t.Fatal("the successful attempt did not publish its delayed fork")
	}
	assertQueueOwnsOnly(t, received(s.scheduler), delayed[1])
	assertNextDelayedFork(t, s, delayed[1])
}

// The competing writer commits first; the resumed slice restores and retries.
func TestResumedSliceRetriesConcurrentWrite(t *testing.T) {
	store := newConflictTestStore(t)
	descriptor, competitor := competingWriterDescriptor(store)
	s := newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{}, 1, descriptor)
	defer s.Stop()

	owner := types.ObjID(7802)
	ticks, seconds := foregroundTaskLimits(nil)
	queued := NewTaskFull(3102, owner, compileTestProgram(t, s.registry, `
suspend(0);
start_competitor();
#0.v = #0.v + 1;
return #0.v;
`), ticks, seconds)
	makeTestWizard(queued.Context, store)
	defer removeTasksForOwner(s, owner)

	if err := s.runTask(queued); err != nil {
		t.Fatalf("runTask failed: %v", err)
	}
	runUntilTerminal(t, s, queued)

	if queued.Result.Flow != types.FlowReturn {
		t.Fatalf("resumed task = flow %v err %v, want return", queued.Result.Flow, queued.Result.Error)
	}
	if got := queued.Result.Val.Int(); got != 101 {
		t.Fatalf("resumed task returned %d, want 101 after retry", got)
	}
	if code := competitor.wait(t); code != types.E_NONE {
		t.Fatalf("competing commit = %v, want successful competing commit", code)
	}
	if got := readRootV(t, store); got != 101 {
		t.Fatalf("#0.v = %d, want 101", got)
	}
	if store.CommitRetries() != 1 || store.CommitEscalations() != 0 {
		t.Fatalf("retries=%d escalations=%d, want 1 retry without escalation", store.CommitRetries(), store.CommitEscalations())
	}
}

// A retry replaces the task's context. The attempt that lost must release its
// snapshot then, not leave it registered until a collection finalizes it: a
// registered snapshot holds the history floor.
func TestRetriedAttemptReleasesItsSnapshot(t *testing.T) {
	// With the collector off, only an explicit release can deregister.
	defer debug.SetGCPercent(debug.SetGCPercent(-1))

	store := newConflictTestStore(t)
	descriptor, competitor := competingWriterDescriptor(store)
	s := newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{}, 1, descriptor)
	defer s.Stop()

	owner := types.ObjID(7803)
	ticks, seconds := foregroundTaskLimits(nil)
	queued := NewTaskFull(3103, owner, compileTestProgram(t, s.registry, `
suspend(0);
start_competitor();
#0.v = #0.v + 1;
return #0.v;
`), ticks, seconds)
	makeTestWizard(queued.Context, store)
	defer removeTasksForOwner(s, owner)

	if err := s.runTask(queued); err != nil {
		t.Fatalf("runTask failed: %v", err)
	}
	runUntilTerminal(t, s, queued)
	if code := competitor.wait(t); code != types.E_NONE {
		t.Fatalf("competing commit = %v, want successful competing commit", code)
	}
	if store.CommitRetries() != 1 {
		t.Fatalf("retries=%d, want 1", store.CommitRetries())
	}
	if readers := store.HistoryStats().Readers; readers != 0 {
		t.Fatalf("%d snapshots are still registered after the task finished, want 0", readers)
	}
}

// Forked children retry their continuation after a committed suspend(0).
func TestForkedContinuationRetriesConcurrentWrite(t *testing.T) {
	store := newConflictTestStore(t)
	descriptor, competitor := competingWriterDescriptor(store)
	s := newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{}, 1, descriptor)
	defer s.Stop()

	owner := types.ObjID(7803)
	ticks, seconds := foregroundTaskLimits(nil)
	parent := NewTaskFull(3103, owner, compileTestProgram(t, s.registry, `
fork (0)
  suspend(0);
  start_competitor();
  #0.v = #0.v + 1;
endfork
return 0;
`), ticks, seconds)
	makeTestWizard(parent.Context, store)
	defer removeTasksForOwner(s, owner)

	if err := s.runTask(parent); err != nil {
		t.Fatalf("runTask(parent) failed: %v", err)
	}
	child := findForkedChild(s, owner)
	if child == nil {
		t.Fatal("fork did not create a child task")
	}
	runUntilTerminal(t, s, child)

	if child.GetState() != task.TaskCompleted || child.Result.Flow == types.FlowException {
		t.Fatalf("forked child = state %v flow %v err %v, want completed without exception", child.GetState(), child.Result.Flow, child.Result.Error)
	}
	if code := competitor.wait(t); code != types.E_NONE {
		t.Fatalf("competing commit = %v, want successful competing commit", code)
	}
	if got := readRootV(t, store); got != 101 {
		t.Fatalf("#0.v = %d, want 101", got)
	}
}

// dump_database() queues a request even inside a gate-holding slice. The host
// must handle the request independently after its caller can release the gate.
func TestDumpDatabaseInGatedSliceQueuesCheckpointRequest(t *testing.T) {
	store := newConflictTestStore(t)
	s := newRuntimeWithWorkerCount(store, config.Options{}, 1)
	defer s.Stop()

	checkpoints := 0
	requested := make(chan struct{}, 1)
	configureTestHost(s.Session(), func(host *builtins.Host) {
		host.Checkpoint = func() error {
			checkpoints++
			requested <- struct{}{}
			return nil
		}
	})

	owner := types.ObjID(7804)
	ticks, seconds := foregroundTaskLimits(nil)
	queued := NewTaskFull(3104, owner, compileTestProgram(t, s.registry, `
suspend(0);
#0.v = 7;
return dump_database();
`), ticks, seconds)
	makeTestWizard(queued.Context, store)
	defer removeTasksForOwner(s, owner)

	if err := s.runTask(queued); err != nil {
		t.Fatalf("runTask failed: %v", err)
	}
	runUntilTerminal(t, s, queued)

	if queued.Result.Flow != types.FlowReturn || queued.Result.Val.Int() != 0 {
		t.Fatalf("task = flow %v err %v val %v, want return 0", queued.Result.Flow, queued.Result.Error, queued.Result.Val)
	}
	if checkpoints != 1 {
		t.Fatalf("checkpoints = %d, want exactly 1", checkpoints)
	}
	// The host queues the request; the server loop performs it independently.
	<-requested
	grant, _ := store.AcquireExclusive(context.Background())
	grant.Release()
	if got := readRootV(t, store); got != 7 {
		t.Fatalf("committed value = %d", got)
	}
}
