package engine

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
	"github.com/MongooseMoo/barn/vm"
)

func newTestRegistry() *builtins.Session {
	return builtins.NewSession(builtins.NewRegistry(), builtins.NoHost())
}

func configureTestHost(session *builtins.Session, configure func(*builtins.Host)) {
	host := session.Host()
	configure(&host)
	session.ConfigureHost(host)
}

func TestResumeReadingTaskClaimsBeforeSynchronousDispatch(t *testing.T) {
	s := NewRuntime(dbstore.NewStore())
	defer s.Stop()

	reading := NewTaskFull(6001, 7, nil, 1000, 1)
	reading.SetVM(&vm.VM{}) // A saved VM makes a queued task scheduler-eligible.
	reading.SetState(task.TaskSuspended)
	reading.ReadingPlayer = 7
	s.mu.Lock()
	s.taskManager.RegisterTask(reading)
	s.mu.Unlock()
	s.taskManager.RegisterTask(reading)
	defer s.taskManager.RemoveTask(reading.ID)

	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var starts atomic.Int32
	s.lifecycle.ExecutionStartObserver = func() {
		starts.Add(1)
		entered <- struct{}{}
		<-release
	}

	resumed := make(chan bool, 1)
	go func() { resumed <- s.ResumeReadingTask(7, "password") }()

	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("synchronous resume did not enter runTask")
	}

	// The resumed task is paused immediately on entry to runTask. A queued
	// publication would let this scheduler pass dispatch the same saved VM.
	if got := s.ProcessReadyTasks(); got != 0 {
		t.Fatalf("ProcessReadyTasks() dispatched %d already-claimed task(s), want 0", got)
	}
	close(release)
	if !<-resumed {
		t.Fatal("ResumeReadingTask() = false, want true")
	}
	if got := starts.Load(); got != 1 {
		t.Fatalf("runTask starts = %d, want exactly 1", got)
	}
}

func TestResumeReadingTaskWaitsForPhysicalHandoff(t *testing.T) {
	s := NewRuntime(dbstore.NewStore())
	defer s.Stop()
	program := compileTestProgram(t, s.registry, "return 1;")
	reading := NewTaskFull(6002, 7, program, 1000, 1)
	s.taskManager.RegisterTask(reading)
	defer s.taskManager.RemoveTask(reading.ID)
	if !s.acquireTaskExecution(reading) {
		t.Fatal("failed to acquire the reader's original execution lease")
	}
	reading.SetReadingPlayer(7)
	reading.SuspendIndefinite()

	entered := make(chan struct{}, 1)
	s.lifecycle.ExecutionStartObserver = func() { entered <- struct{}{} }
	resumed := make(chan bool, 1)
	go func() { resumed <- s.ResumeReadingTask(7, "received input") }()
	select {
	case <-entered:
		t.Error("input started a second slice before the reader handed off")
	case <-time.After(100 * time.Millisecond):
	}
	s.releaseTaskExecution(reading.ID)
	select {
	case ok := <-resumed:
		if !ok {
			t.Error("input was lost instead of resuming the handed-off reader")
		}
	case <-time.After(time.Second):
		t.Fatal("input did not resume the reader after handoff")
	}
}

func TestKillingReaderCancelsAdmissionWithoutReplacingSliceCancel(t *testing.T) {
	const player types.ObjID = 7
	runtime := newRuntimeWithWorkerCount(dbstore.NewStore(), config.Options{AdmissionLimit: 1}, 1)
	defer runtime.Stop()
	held, err := runtime.admission.Enter(t.Context(), inputAdmissionKey(player))
	if err != nil {
		t.Fatal(err)
	}
	defer held.Finish()

	reader := NewTask(6003, player, 1000, 1)
	reader.SetReadingPlayer(player)
	reader.SuspendIndefinite()
	runtime.taskManager.RegisterTask(reader)
	sliceCtx, cancelSlice := context.WithCancel(t.Context())
	defer cancelSlice()
	reader.SetCancelFunc(cancelSlice)

	resumed := make(chan bool, 1)
	go func() { resumed <- runtime.ResumeReadingTask(player, "input") }()
	waitAdmission(t, runtime, 1)
	reader.Kill()
	select {
	case got := <-resumed:
		if got {
			t.Error("killed reader was resumed")
		}
	case <-time.After(time.Second):
		t.Fatal("kill did not release the reader's admission wait")
	}
	if sliceCtx.Err() != context.Canceled {
		t.Fatal("reader admission replaced the slice's cancellation callback")
	}
}

func TestConfigureVMStackLimitReadsLiveServerOption(t *testing.T) {
	store := dbstore.NewStore()
	system := dbstore.NewObjectBuilder(0)
	system.SetProperty("server_options", dbstore.NewProperty(
		types.NewObj(1), 0, dbstore.PropRead|dbstore.PropWrite, false, true,
	))
	if err := store.Add(system.Build()); err != nil {
		t.Fatalf("add system object: %v", err)
	}
	options := dbstore.NewObjectBuilder(1)
	options.SetProperty("max_stack_depth", dbstore.NewProperty(
		types.NewInt(60), 0, dbstore.PropRead, false, true,
	))
	if err := store.Add(options.Build()); err != nil {
		t.Fatalf("add server options object: %v", err)
	}

	machine := vm.NewVM(store, builtins.NewSession(builtins.NewRegistry(), builtins.NoHost()))
	configureVMStackLimit(machine, newTestRegistry())
	if machine.MaxStackDepth != 60 {
		t.Fatalf("VM max stack depth = %d, want live $server_options value 60", machine.MaxStackDepth)
	}
}

func TestCreateForkedTaskUsesCurrentProgrammer(t *testing.T) {
	store := dbstore.NewStore()
	s := NewRuntime(store)
	defer s.Stop()

	program := compileTestProgram(t, s.registry, "return 1;")
	parent := NewTaskFull(6101, 3, program, 1000, 1)
	parent.Programmer = 3
	parent.Context.Programmer = 2

	forkID := s.CreateForkedTask(&parent.State, &types.ForkInfo{
		Body:      &bytecode.ForkBody{Parent: program, Offset: 0, Length: len(program.Code)},
		ThisObj:   0,
		ThisValue: types.NewObj(0),
		Player:    3,
		Caller:    3,
		Verb:      "delayed",
		VerbLoc:   0,
		Variables: map[string]types.Value{
			"marker": types.NewStr("current-programmer"),
		},
	})
	defer s.taskManager.RemoveTask(forkID)

	forked := s.taskManager.GetTask(forkID)
	if forked == nil {
		t.Fatalf("forked task %d was not registered", forkID)
	}
	if got, want := forked.Programmer, types.ObjID(2); got != want {
		t.Fatalf("forked task programmer = #%d, want current task programmer #%d", got, want)
	}
	if got, want := forked.ToQueuedTaskInfo(false).Get(5).Obj(), types.ObjID(2); got != want {
		t.Fatalf("queued task programmer = #%d, want current task programmer #%d", got, want)
	}
}

// newSiblingForks creates n forks of one verb on one object that have not
// run, each forked by its own parent task, and returns them with the parents.
// fromCommand makes each parent a player's command.
func newSiblingForks(t *testing.T, s *Runtime, n int, fromCommand bool) (forks, parents []*Task) {
	t.Helper()
	receivers := make([]types.Value, n)
	for i := range receivers {
		receivers[i] = types.NewObj(7)
	}
	return newReceiverForks(t, s, fromCommand, receivers...)
}

func newReceiverForks(t *testing.T, s *Runtime, fromCommand bool, receivers ...types.Value) (forks, parents []*Task) {
	t.Helper()
	program := compileTestProgram(t, s.registry, "x = 1; y = 2; return x + y;")
	for i, receiver := range receivers {
		parent := NewTaskFull(int64(6102+i), 3, program, 1000, 1)
		parent.FromCommand = fromCommand
		forkID := s.CreateForkedTask(&parent.State, &types.ForkInfo{
			Body:      &bytecode.ForkBody{Parent: program, Offset: 0, Length: len(program.Code)},
			ThisObj:   7,
			ThisValue: receiver,
			Player:    3,
			Caller:    3,
			Verb:      "_enqueue",
			VerbLoc:   7,
		})
		t.Cleanup(func() { s.taskManager.RemoveTask(forkID) })
		forks = append(forks, s.taskManager.GetTask(forkID))
		parents = append(parents, parent)
	}
	return forks, parents
}

// The scheduler asks for a task's lane on every scan. Extracting the fork body
// to answer cost 4.8% of all CPU on the Mongoose workload.
func TestForkFirstRunLaneDoesNotExtractTheForkBody(t *testing.T) {
	s := NewRuntime(dbstore.NewStore())
	defer s.Stop()
	background, _ := newSiblingForks(t, s, 1, false)
	commanded, parents := newSiblingForks(t, s, 1, true)

	if got, want := forkFirstRunLane(background[0]), any(forkLane{this: 7, verb: "_enqueue"}); got != want {
		t.Fatalf("background fork lane = %v, want %v", got, want)
	}
	// Boxing the key is the one allocation; extracting a program is many.
	if allocs := testing.AllocsPerRun(100, func() { forkFirstRunLane(background[0]) }); allocs > 1 {
		t.Fatalf("forkFirstRunLane allocates %.0f times per call, want at most 1", allocs)
	}
	if got := forkFirstRunLane(commanded[0]); got != any(commanded[0]) {
		t.Fatalf("command's fork lane = %v, want the fork's own task", got)
	}
	if allocs := testing.AllocsPerRun(100, func() { forkFirstRunLane(commanded[0]) }); allocs != 0 {
		t.Fatalf("forkFirstRunLane allocates %.0f times per call for a command's fork, want none", allocs)
	}
	parents[0].SetState(task.TaskCompleted)
	if got, want := forkFirstRunLane(commanded[0]), any(forkLane{this: 7, verb: "_enqueue"}); got != want {
		t.Fatalf("finished command's fork lane = %v, want %v", got, want)
	}
}

// dispatchFirstRuns enqueues forks that have not run and reports how many of
// them one dispatch starts at once.
func dispatchFirstRuns(t *testing.T, rt *Runtime, forks []*Task) int {
	t.Helper()
	release := make(chan struct{})
	sched := newScheduler(len(forks), taskIsConflictRetryable, func(*Task) error {
		<-release
		return nil
	})
	t.Cleanup(sched.Stop)
	sched.SetLane(forkFirstRunLane)
	sched.affinity = rt.taskAffinity
	for _, f := range forks {
		if taskIsConflictRetryable(f) {
			t.Fatalf("fork %d counts as batch-retryable; this test needs first runs", f.ID)
		}
		// Transfer the fixture from the runtime's queue to this scheduler.
		f.dropWaiting()
		sched.Enqueue(f)
	}
	settled := make(chan struct{}, len(forks))
	n := sched.Dispatch(time.Now(), nil, func(*Task) bool { return true }, func(schedulerResult) { settled <- struct{}{} })
	close(release)
	for i := 0; i < n; i++ {
		<-settled
	}
	return n
}

func TestForkFirstRunLaneUsesWaifReceiver(t *testing.T) {
	s := NewRuntime(dbstore.NewStore())
	defer s.Stop()
	first, second := types.NewWaif(7, 3), types.NewWaif(7, 3)
	forks, _ := newReceiverForks(t, s, false, first, second, first)
	if n := dispatchFirstRuns(t, s, forks); n != 2 {
		t.Fatalf("dispatched %d out of three forks on two WAIF receivers, want 2", n)
	}
}

// A command waits for its fork's first slice, so with one lane per verb every
// say waited behind the other players' $events:_enqueue deliveries, and at 16
// players one delivery that kept losing commits held them all past the
// harness's 10 s deadline. Forks of players' commands start side by side;
// background forks of one verb still start one at a time.
func TestCommandForkFirstRunsDispatchTogether(t *testing.T) {
	s := NewRuntime(dbstore.NewStore())
	defer s.Stop()
	commanded, _ := newSiblingForks(t, s, 3, true)
	if n := dispatchFirstRuns(t, s, commanded); n != len(commanded) {
		t.Fatalf("dispatched %d sibling forks of commands at once, want %d", n, len(commanded))
	}
	background, _ := newSiblingForks(t, s, 3, false)
	if n := dispatchFirstRuns(t, s, background); n != 1 {
		t.Fatalf("dispatched %d sibling background forks at once, want 1", n)
	}
}

func TestTaskSnapshotsExcludeKilledSuspendedVMTask(t *testing.T) {
	store := dbstore.NewStore()
	s := NewRuntime(store)
	defer s.Stop()

	ticks, seconds := backgroundTaskLimits(nil)
	killed := NewTaskFull(
		6200,
		3,
		compileTestProgram(t, s.registry, "suspend(100);"),
		ticks,
		seconds,
	)
	s.populateContextDependencies(killed.Context)
	killed.IsForked = true
	killed.ForkCreator = s
	s.QueueTask(killed)
	defer s.taskManager.RemoveTask(killed.ID)

	if got := s.ProcessReadyTasks(); got != 1 {
		t.Fatalf("scheduler pass ran %d tasks, want 1", got)
	}
	if got := killed.GetState(); got != task.TaskSuspended {
		t.Fatalf("task state = %s, want suspended", got)
	}
	if killed.VM() == nil {
		t.Fatal("suspended task has no saved VM")
	}

	killed.Kill()
	queued, suspended := s.TaskSnapshots()
	if len(queued) != 0 || len(suspended) != 0 {
		t.Fatalf("checkpoint captured killed task: queued=%d suspended=%d", len(queued), len(suspended))
	}
}

func TestCreateForkedTaskReportsParentSourceLine(t *testing.T) {
	store := dbstore.NewStore()
	s := NewRuntime(store)
	defer s.Stop()

	program := &bytecode.Program{
		Code: []byte{byte(bytecode.OP_RETURN_NONE)},
		LineInfo: []bytecode.LineEntry{{
			StartIP: 0,
			Line:    6,
		}},
	}
	parent := NewTaskFull(6102, 3, program, 1000, 1)

	forkID := s.CreateForkedTask(&parent.State, &types.ForkInfo{
		Body:      &bytecode.ForkBody{Parent: program, Offset: 0, Length: len(program.Code)},
		ThisObj:   0,
		ThisValue: types.NewObj(0),
		Player:    3,
		Caller:    3,
		Verb:      "delayed",
		VerbLoc:   0,
	})
	defer s.taskManager.RemoveTask(forkID)

	forked := s.taskManager.GetTask(forkID)
	if forked == nil {
		t.Fatalf("forked task %d was not registered", forkID)
	}
	if got, want := forked.ToQueuedTaskInfo(false).Get(8).Int(), int64(6); got != want {
		t.Fatalf("queued task line = %d, want fork body source line %d", got, want)
	}
}
