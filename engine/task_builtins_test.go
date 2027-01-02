package engine

import (
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func newTaskBuiltinExecution() *builtins.Execution {
	session := builtins.NewSession(builtins.NewRegistry(), builtins.NoHost())
	return session.NewExecution(task.NewContext(), nil)
}

func wireTestTaskManager(ctx *builtins.Execution) *TaskManager {
	manager := NewTaskManager()
	host := ctx.Session.Host()
	host.TaskManager = manager
	ctx.Session.ConfigureHost(host)
	return manager
}

func callTaskBuiltin(name string, ctx *builtins.Execution, args []types.Value) types.Result {
	fn, ok := ctx.Registry.Get(name)
	if !ok {
		panic("unknown test builtin: " + name)
	}
	return fn(ctx, args)
}

// Toast lists the task and hides the object (anonymizing_var_ref).
func TestQueuedTasksHidesAnonymousThisFromUnrelatedViewer(t *testing.T) {
	store := dbstore.NewStore()
	if err := store.Add(dbstore.NewObject(0, 0)); err != nil {
		t.Fatalf("add root: %v", err)
	}
	anon, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 1, true)
	if errCode != types.E_NONE {
		t.Fatalf("create anonymous object: %v", errCode)
	}

	const taskID = int64(91872)
	taskValue := NewTask(taskID, 2, 1000, 1)
	taskValue.VerbName = "delayed"
	taskValue.PushFrame(types.ActivationFrame{
		This:       anon,
		ThisValue:  types.NewAnon(anon),
		Programmer: 2,
		Verb:       "delayed",
		VerbLoc:    0,
		Player:     2,
	})
	ctx := newTaskBuiltinExecution()
	ctx.Store = store
	ctx.Programmer = 2
	ctx.Player = 2
	manager := wireTestTaskManager(ctx)
	manager.RegisterTask(taskValue)
	taskValue.SuspendSeconds(100)
	defer manager.RemoveTask(taskID)

	result := callTaskBuiltin("queued_tasks", ctx, nil)
	if result.IsError() {
		t.Fatalf("queued_tasks failed: %v", result.Error)
	}
	if result.Val.Len() != 1 || result.Val.Get(1).Get(1).Int() != taskID {
		t.Fatalf("queued_tasks() = %v, want task %d", result.Val, taskID)
	}
	if this := result.Val.Get(1).Get(9); this.Type() != types.TYPE_ANON || this.ID() == anon {
		t.Fatalf("queued_tasks() shows this %v, want a hidden anonymous object", this)
	}
	count := callTaskBuiltin("queued_tasks", ctx, []types.Value{types.NewInt(1), types.NewInt(1)})
	if count.IsError() || count.Val.Int() != 1 {
		t.Fatalf("queued_tasks(1, 1) = %+v, want 1", count)
	}
}

func TestQueuedTasksUsesToastVisibilityAndArgumentSemantics(t *testing.T) {
	const programmerTwoTaskID = int64(91873)
	const programmerThreeTaskID = int64(91874)

	programmerTwoTask := NewTask(programmerTwoTaskID, 3, 1000, 1)
	programmerTwoTask.VerbName = "programmer_two_delayed"
	programmerTwoTask.ForkInfo = &types.ForkInfo{
		Variables: map[string]types.Value{
			"marker": types.NewStr("programmer-two"),
		},
	}
	programmerTwoTask.PushFrame(types.ActivationFrame{
		This:       0,
		ThisValue:  types.NewObj(0),
		Programmer: 2,
		Verb:       "programmer_two_delayed",
		VerbLoc:    0,
		Player:     3,
	})
	programmerTwoTask.SetState(task.TaskQueued)

	programmerThreeTask := NewTask(programmerThreeTaskID, 2, 1000, 1)
	programmerThreeTask.VerbName = "programmer_three_delayed"
	programmerThreeTask.ForkInfo = &types.ForkInfo{
		Variables: map[string]types.Value{
			"marker": types.NewStr("programmer-three"),
		},
	}
	programmerThreeTask.PushFrame(types.ActivationFrame{
		This:       0,
		ThisValue:  types.NewObj(0),
		Programmer: 3,
		Verb:       "programmer_three_delayed",
		VerbLoc:    0,
		Player:     2,
	})
	programmerThreeTask.SetState(task.TaskQueued)

	wizard := newTaskBuiltinExecution()
	wizard.Programmer = 99
	makeTestWizard(wizard.Context, nil)
	manager := wireTestTaskManager(wizard)
	manager.RegisterTask(programmerTwoTask)
	manager.RegisterTask(programmerThreeTask)
	defer manager.RemoveTask(programmerTwoTaskID)
	defer manager.RemoveTask(programmerThreeTaskID)

	plainResult := callTaskBuiltin("queued_tasks", wizard, nil)
	if plainResult.IsError() {
		t.Fatalf("queued_tasks() failed: %v", plainResult.Error)
	}
	plainFound := false
	for _, entry := range plainResult.Val.Elements() {
		if entry.Get(1).Int() != programmerTwoTaskID {
			continue
		}
		plainFound = true
		if entry.Len() != 10 {
			t.Fatalf("queued_tasks() entry length = %d, want 10", entry.Len())
		}
	}
	if !plainFound {
		t.Fatal("wizard queued_tasks() did not expose another programmer's task")
	}

	extendedResult := callTaskBuiltin("queued_tasks", wizard, []types.Value{types.NewInt(1)})
	if extendedResult.IsError() {
		t.Fatalf("queued_tasks(1) failed: %v", extendedResult.Error)
	}
	extendedFound := false
	for _, entry := range extendedResult.Val.Elements() {
		if entry.Get(1).Int() != programmerTwoTaskID {
			continue
		}
		extendedFound = true
		if entry.Len() != 11 {
			t.Fatalf("queued_tasks(1) entry length = %d, want 11", entry.Len())
		}
		marker, ok := entry.Get(11).MapGet(types.NewStr("marker"))
		if !ok || marker.Str() != "programmer-two" {
			t.Fatalf("queued_tasks(1) marker = %v, %v; want programmer-two, true", marker, ok)
		}
	}
	if !extendedFound {
		t.Fatal("wizard queued_tasks(1) did not expose another programmer's task")
	}

	extendedTwoArgResult := callTaskBuiltin("queued_tasks",
		wizard,
		[]types.Value{types.NewInt(1), types.NewInt(0)},
	)
	if extendedTwoArgResult.IsError() {
		t.Fatalf("queued_tasks(1, 0) failed: %v", extendedTwoArgResult.Error)
	}
	extendedTwoArgFound := false
	for _, entry := range extendedTwoArgResult.Val.Elements() {
		if entry.Get(1).Int() != programmerTwoTaskID {
			continue
		}
		extendedTwoArgFound = true
		if entry.Len() != 11 {
			t.Fatalf("queued_tasks(1, 0) entry length = %d, want 11", entry.Len())
		}
		marker, ok := entry.Get(11).MapGet(types.NewStr("marker"))
		if !ok || marker.Str() != "programmer-two" {
			t.Fatalf("queued_tasks(1, 0) marker = %v, %v; want programmer-two, true", marker, ok)
		}
	}
	if !extendedTwoArgFound {
		t.Fatal("wizard queued_tasks(1, 0) did not expose another programmer's task")
	}

	programmer := newTaskBuiltinExecution()
	programmer.Programmer = 2
	programmer.Registry = wizard.Registry
	programmer.Session = wizard.Session

	visibleResult := callTaskBuiltin("queued_tasks", programmer, nil)
	if visibleResult.IsError() {
		t.Fatalf("programmer queued_tasks() failed: %v", visibleResult.Error)
	}
	sawOwnProgrammer := false
	for _, entry := range visibleResult.Val.Elements() {
		switch entry.Get(1).Int() {
		case programmerTwoTaskID:
			sawOwnProgrammer = true
		case programmerThreeTaskID:
			t.Fatal("nonwizard queued_tasks() exposed another programmer's task")
		}
	}
	if !sawOwnProgrammer {
		t.Fatal("nonwizard queued_tasks() omitted its own programmer task")
	}

	countResult := callTaskBuiltin("queued_tasks",
		programmer,
		[]types.Value{types.NewInt(0), types.NewInt(1)},
	)
	if countResult.IsError() {
		t.Fatalf("queued_tasks(0, 1) failed: %v", countResult.Error)
	}
	if got, want := countResult.Val.Int(), int64(visibleResult.Val.Len()); got != want {
		t.Fatalf("queued_tasks(0, 1) = %d, want visible count %d", got, want)
	}
}

func BenchmarkQueuedTasksFiltered(b *testing.B) {
	ctx := newTaskBuiltinExecution()
	ctx.Programmer = 2
	manager := wireTestTaskManager(ctx)
	for id := int64(1); id <= 256; id++ {
		state := NewTask(id, 2, 1000, 1)
		programmer := types.ObjID(3)
		if id == 1 {
			programmer = 2
		}
		state.PushFrame(types.ActivationFrame{This: 0, ThisValue: types.NewObj(0), Programmer: programmer})
		state.ForkInfo = &types.ForkInfo{Variables: map[string]types.Value{
			"first": types.NewInt(1), "second": types.NewInt(2), "third": types.NewInt(3),
		}}
		manager.RegisterTask(state)
		state.SuspendSeconds(100)
	}
	for _, mode := range []struct {
		name string
		args []types.Value
	}{
		{name: "ListWithVariables", args: []types.Value{types.NewInt(1)}},
		{name: "CountWithVariables", args: []types.Value{types.NewInt(1), types.NewInt(1)}},
	} {
		b.Run(mode.name, func(b *testing.B) {
			result := callTaskBuiltin("queued_tasks", ctx, mode.args)
			if result.IsError() || (result.Val.Type() == types.TYPE_LIST && result.Val.Len() != 1) ||
				(result.Val.Type() == types.TYPE_INT && result.Val.Int() != 1) {
				b.Fatalf("queued_tasks result = %+v, want one visible task", result)
			}
			b.ReportAllocs()
			for b.Loop() {
				callTaskBuiltin("queued_tasks", ctx, mode.args)
			}
		})
	}
}

func TestCallersStackAllocation(t *testing.T) {
	taskValue := NewTask(91877, 2, 1000, 1)
	taskValue.PushFrame(types.ActivationFrame{
		This: 7, ThisValue: types.NewObj(7), Programmer: 2, Verb: "caller", VerbLoc: 8,
		Player: 3, LineNumber: 14,
	})
	taskValue.PushFrame(types.ActivationFrame{
		This: 8, ThisValue: types.NewObj(8), Programmer: 2, Verb: "current", VerbLoc: 8,
		Player: 3, LineNumber: 1,
	})
	ctx := newTaskBuiltinExecution()
	ctx.Task = &taskValue.State
	ctx.TaskID, ctx.Programmer, ctx.Verb = 91877, 2, "current"
	args := []types.Value{types.NewInt(1)}
	wantCaller := types.NewList([]types.Value{
		types.NewObj(7), types.NewStr("caller"), types.NewObj(2),
		types.NewObj(8), types.NewObj(3), types.NewInt(14),
	})
	wantMove := types.NewList([]types.Value{
		types.NewObj(types.ObjNothing), types.NewStr("move"), types.NewObj(types.ObjNothing),
		types.NewObj(types.ObjNothing), types.NewObj(3), types.NewInt(2),
	})
	for _, tt := range []struct {
		name      string
		builtin   string
		want      types.Value
		maxAllocs float64
	}{
		{name: "ordinary", want: types.NewList([]types.Value{wantCaller}), maxAllocs: 5},
		{name: "move continuation", builtin: "move", want: types.NewList([]types.Value{wantMove, wantCaller}), maxAllocs: 8},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.builtin != "" {
				taskValue.SetTopFrameBuiltinCaller(tt.builtin, 2)
			}
			got := callTaskBuiltin("callers", ctx, args)
			if got.IsError() || !got.Val.Equal(tt.want) {
				t.Fatalf("callers returned %v, want %v", got, tt.want)
			}
			allocs := testing.AllocsPerRun(100, func() {
				callTaskBuiltin("callers", ctx, args)
			})
			if allocs > tt.maxAllocs {
				t.Fatalf("callers allocated %v times, want at most %v", allocs, tt.maxAllocs)
			}
		})
	}
	stack := taskValue.GetCallStack()
	if top := stack[len(stack)-1]; top.BuiltinCaller != "move" || top.BuiltinPC != 2 {
		t.Fatalf("callers modified the task's current frame: %#v", top)
	}
}

// BenchmarkCallersFormatting includes reading the task stack and builtin dispatch.
func BenchmarkCallersFormatting(b *testing.B) {
	for _, tt := range []struct {
		name        string
		depth       int
		builtin     string
		includeLine int64
	}{
		{name: "shallow", depth: 2},
		{name: "deep", depth: 32, includeLine: 1},
		{name: "continuation", depth: 8, builtin: "move", includeLine: 1},
	} {
		b.Run(tt.name, func(b *testing.B) {
			taskValue := NewTask(91877, 2, 1000, 1)
			for range tt.depth {
				taskValue.PushFrame(types.ActivationFrame{
					This: 7, Programmer: 2, Verb: "caller", VerbLoc: 8,
					Player: 3, LineNumber: 14,
				})
			}
			rows := tt.depth - 1
			if tt.builtin != "" {
				taskValue.SetTopFrameBuiltinCaller(tt.builtin, 2)
				rows++
			}
			ctx := newTaskBuiltinExecution()
			ctx.Task = &taskValue.State
			ctx.TaskID, ctx.Programmer, ctx.Verb = 91877, 2, "current"
			args := []types.Value{types.NewInt(tt.includeLine)}
			b.ReportAllocs()
			for b.Loop() {
				result := callTaskBuiltin("callers", ctx, args)
				if result.IsError() || result.Val.Len() != rows {
					b.Fatalf("callers returned %v", result)
				}
			}
		})
	}
}

// BenchmarkTaskStackFormatting measures the language-visible observer, including
// task lookup, frame snapshots and list construction, with a suspended real task.
func BenchmarkTaskStackFormatting(b *testing.B) {
	for _, variables := range []bool{false, true} {
		name := "lines"
		if variables {
			name = "lines_and_variables"
		}
		b.Run(name, func(b *testing.B) {
			const taskID = int64(91876)
			taskValue := NewTask(taskID, 2, 1000, 1)
			for range 8 {
				taskValue.PushFrame(types.ActivationFrame{
					This: 7, Programmer: 2, Verb: "suspended", VerbLoc: 8,
					Player: 3, LineNumber: 14,
					RuntimeVariables: types.NewMap([][2]types.Value{
						{types.NewStr("marker"), types.NewInt(42)},
					}),
				})
			}
			taskValue.SetState(task.TaskSuspended)
			ctx := newTaskBuiltinExecution()
			ctx.TaskID, ctx.Programmer = 1, 2
			manager := wireTestTaskManager(ctx)
			store := dbstore.NewStore()
			ctx.StoreTxn = store.DirectTxn()
			manager.SetTaskRows(store)
			manager.RegisterTask(taskValue)
			defer manager.RemoveTask(taskID)
			args := []types.Value{types.NewInt(taskID), types.NewInt(1), types.NewInt(0)}
			if variables {
				args[2] = types.NewInt(1)
			}
			b.ReportAllocs()
			for b.Loop() {
				result := callTaskBuiltin("task_stack", ctx, args)
				if result.IsError() || result.Val.Len() != 8 {
					b.Fatalf("task_stack returned %v", result)
				}
			}
		})
	}
}

func TestTaskStackThirdArgumentIncludesRuntimeVariables(t *testing.T) {
	const taskID = int64(91875)
	runtimeVariables := types.NewMap([][2]types.Value{
		{types.NewStr("zeta"), types.NewInt(1)},
		{types.NewStr("alpha"), types.NewInt(2)},
	})
	taskValue := NewTask(taskID, 2, 1000, 1)
	taskValue.PushFrame(types.ActivationFrame{
		This:             7,
		ThisValue:        types.NewObj(7),
		Programmer:       2,
		Verb:             "suspended",
		VerbLoc:          8,
		Player:           3,
		LineNumber:       14,
		RuntimeVariables: runtimeVariables,
	})
	taskValue.SetState(task.TaskSuspended)

	ctx := newTaskBuiltinExecution()
	ctx.TaskID = 1
	ctx.Programmer = 2
	manager := wireTestTaskManager(ctx)
	store := dbstore.NewStore()
	ctx.StoreTxn = store.DirectTxn()
	manager.SetTaskRows(store)
	manager.RegisterTask(taskValue)
	defer manager.RemoveTask(taskID)

	withLines := callTaskBuiltin("task_stack", ctx, []types.Value{
		types.NewInt(taskID),
		types.NewInt(1),
		types.NewInt(1),
	})
	if withLines.IsError() {
		t.Fatalf("task_stack(id, 1, 1) failed: %v", withLines.Error)
	}
	frame := withLines.Val.Get(1)
	if got, want := frame.Len(), 7; got != want {
		t.Fatalf("task_stack(id, 1, 1) frame length = %d, want %d", got, want)
	}
	if got, want := frame.Get(6).Int(), int64(14); got != want {
		t.Fatalf("task_stack(id, 1, 1) line = %d, want %d", got, want)
	}
	keys := frame.Get(7).Keys()
	if len(keys) != 2 || keys[0].Str() != "alpha" || keys[1].Str() != "zeta" {
		t.Fatalf("task_stack(id, 1, 1) variable keys = %v, want [alpha zeta]", keys)
	}
	zeta, ok := frame.Get(7).MapGet(types.NewStr("zeta"))
	if !ok || zeta.Int() != 1 {
		t.Fatalf("task_stack(id, 1, 1) zeta = %v, %v; want 1, true", zeta, ok)
	}
	alpha, ok := frame.Get(7).MapGet(types.NewStr("alpha"))
	if !ok || alpha.Int() != 2 {
		t.Fatalf("task_stack(id, 1, 1) alpha = %v, %v; want 2, true", alpha, ok)
	}

	withoutLines := callTaskBuiltin("task_stack", ctx, []types.Value{
		types.NewInt(taskID),
		types.NewInt(0),
		types.NewInt(1),
	})
	if withoutLines.IsError() {
		t.Fatalf("task_stack(id, 0, 1) failed: %v", withoutLines.Error)
	}
	frame = withoutLines.Val.Get(1)
	if got, want := frame.Len(), 6; got != want {
		t.Fatalf("task_stack(id, 0, 1) frame length = %d, want %d", got, want)
	}
	if got := frame.Get(6); !got.Equal(runtimeVariables) {
		t.Fatalf("task_stack(id, 0, 1) variables = %v, want %v", got, runtimeVariables)
	}

	withoutVariables := callTaskBuiltin("task_stack", ctx, []types.Value{
		types.NewInt(taskID),
		types.NewInt(1),
		types.NewInt(0),
	})
	if withoutVariables.IsError() {
		t.Fatalf("task_stack(id, 1, 0) failed: %v", withoutVariables.Error)
	}
	frame = withoutVariables.Val.Get(1)
	if got, want := frame.Len(), 6; got != want {
		t.Fatalf("task_stack(id, 1, 0) frame length = %d, want %d", got, want)
	}
	if got, want := frame.Get(6).Int(), int64(14); got != want {
		t.Fatalf("task_stack(id, 1, 0) line = %d, want %d", got, want)
	}
}

func TestTaskStackRejectsRetainedTerminalTasks(t *testing.T) {
	for _, state := range []task.TaskState{task.TaskCompleted, task.TaskKilled} {
		t.Run(state.String(), func(t *testing.T) {
			ctx := newTaskBuiltinExecution()
			ctx.TaskID = 1
			ctx.Programmer = 2
			manager := wireTestTaskManager(ctx)
			finished := NewTask(42, 2, 1000, 1)
			finished.SetState(state)
			manager.RegisterTask(finished)
			// The runtime state must reject a terminal task even if its row is live.
			store := dbstore.NewStore()
			ctx.StoreTxn = store.DirectTxn()
			store.PutTaskRow(42, dbstore.TaskRow{Owner: 2, Status: dbstore.TaskRowSuspended})
			result := callTaskBuiltin("task_stack", ctx, []types.Value{types.NewInt(42)})
			if !result.IsError() || result.Error != types.E_INVARG {
				t.Fatalf("task_stack retained %s = %#v, want E_INVARG", state, result)
			}
		})
	}
}

func TestTaskStackReadsRunningTaskActivation(t *testing.T) {
	const taskID = int64(42)
	ctx := newTaskBuiltinExecution()
	ctx.TaskID, ctx.Programmer = 1, 2
	store := dbstore.NewStore()
	ctx.StoreTxn = store.DirectTxn()
	manager := wireTestTaskManager(ctx)
	manager.SetTaskRows(store)
	target := NewTask(taskID, 2, 1000, 1)
	target.PushFrame(types.ActivationFrame{This: 8, Programmer: 2, Verb: "root"})
	target.SetState(task.TaskRunning)
	manager.RegisterTask(target)
	defer manager.RemoveTask(taskID)
	entered, resumed, finished := make(chan struct{}), make(chan struct{}, 1), make(chan struct{})
	go func() {
		target.PushFrame(types.ActivationFrame{This: 9, Programmer: 3, Verb: "nested", LineNumber: 5})
		close(entered)
		<-resumed
		target.PopFrame()
		close(finished)
	}()
	defer func() {
		select {
		case resumed <- struct{}{}:
		default:
		}
		<-finished
	}()
	<-entered
	args := []types.Value{types.NewInt(taskID), types.NewInt(1)}
	if result := callTaskBuiltin("task_stack", ctx, args); result.Error != types.E_PERM {
		t.Fatalf("root programmer observed the active nested frame: %+v", result)
	}
	ctx.Programmer = 3
	result := callTaskBuiltin("task_stack", ctx, args)
	if result.IsError() || result.Val.Len() != 2 || result.Val.Get(1).Get(2).Str() != "nested" || result.Val.Get(1).Get(6).Int() != 5 {
		t.Fatalf("task_stack while running = %+v, want live nested frame at line 5", result)
	}
	if queued := target.ToQueuedTaskInfo(false); queued.Get(7).Str() != "root" {
		t.Fatalf("queued task reported %v, want slice-start verb root", queued.Get(7))
	}
	resumed <- struct{}{}
	<-finished
	ctx.Programmer = 2
	result = callTaskBuiltin("task_stack", ctx, args)
	if result.IsError() || result.Val.Len() != 1 || result.Val.Get(1).Get(2).Str() != "root" {
		t.Fatalf("task_stack after return = %+v, want only the root frame", result)
	}
}

// A recycle sweeper (Mongoose #63:kill_all_tasks) lists queued tasks, reads
// each one's task_stack() and kills those whose frames name a recycled object.
// A login task resumed from read() was mid-slice in $guest:new_guest, calling
// :announce_event on #41040, a number $recycler:_create had reused in that
// still-uncommitted attempt. The sweeper saw those live frames, judged #41040
// recycled and killed the task, so the "guest" line it had read was never
// answered. Toast runs one task at a time: another task only ever sees a VM
// at its suspension point (tasks.cc find_suspended_task), so a running slice
// shows the stack it started from.
func TestTaskStackOfRunningSliceShowsSliceStartStack(t *testing.T) {
	const taskID = int64(42)
	ctx := newTaskBuiltinExecution()
	ctx.TaskID, ctx.Programmer = 1, 2
	store := dbstore.NewStore()
	ctx.StoreTxn = store.DirectTxn()
	makeTestWizard(ctx.Context, store)
	manager := wireTestTaskManager(ctx)
	manager.SetTaskRows(store)
	target := NewTask(taskID, 2, 1000, 1)
	target.PushFrame(types.ActivationFrame{This: 8, Programmer: 2, Verb: "login", LineNumber: 22})
	target.SetState(task.TaskSuspended)
	manager.RegisterTask(target)
	defer manager.RemoveTask(taskID)

	// The runtime starts the resumed slice as runTaskSliceAdmitted does:
	// take the execution lease, then capture the retry state.
	if !target.StartExecution() {
		t.Fatal("StartExecution refused the suspended task")
	}
	target.SetExecutionActive(true)
	_ = captureRetryContext(target)
	// The uncommitted attempt calls further in.
	target.PushFrame(types.ActivationFrame{This: 31, Programmer: 2, Verb: "new_guest"})
	target.PushFrame(types.ActivationFrame{This: 41040, Programmer: 2, Verb: "announce_event"})

	args := []types.Value{types.NewInt(taskID)}
	result := callTaskBuiltin("task_stack", ctx, args)
	if result.IsError() || result.Val.Len() != 1 || result.Val.Get(1).Get(2).Str() != "login" {
		t.Fatalf("task_stack of a running slice = %+v, want only the slice-start frame login", result)
	}

	// Once the slice suspends and releases its lease, its new stack is published.
	target.SetState(task.TaskSuspended)
	target.SetExecutionActive(false)
	result = callTaskBuiltin("task_stack", ctx, args)
	if result.IsError() || result.Val.Len() != 3 || result.Val.Get(1).Get(2).Str() != "announce_event" {
		t.Fatalf("task_stack after the slice suspended = %+v, want its three frames", result)
	}
}

func TestTaskStackReadsTaskRow(t *testing.T) {
	const taskID int64 = 42
	args := []types.Value{types.NewInt(taskID)}
	store := dbstore.NewStore()
	ctx := newTaskBuiltinExecution()
	ctx.TaskID, ctx.Programmer = 1, 2
	manager := wireTestTaskManager(ctx)
	manager.SetTaskRows(store)
	target := NewTask(taskID, 2, 1000, 1)
	target.PushFrame(types.ActivationFrame{Programmer: 2, Verb: "park"})
	target.SetState(task.TaskSuspended)
	manager.RegisterTask(target)

	t.Run("staged kill", func(t *testing.T) {
		tx := store.BeginSnapshot(0)
		defer tx.Release()
		ctx.StoreTxn = tx
		if result := callTaskBuiltin("task_stack", ctx, args); result.IsError() || result.Val.Len() != 1 {
			t.Fatalf("task_stack before kill = %#v, want one frame", result)
		}
		if result := callTaskBuiltin("kill_task", ctx, args); result.IsError() {
			t.Fatalf("kill_task = %v", result.Error)
		}
		if result := callTaskBuiltin("task_stack", ctx, args); !result.IsError() || result.Error != types.E_INVARG {
			t.Fatalf("task_stack after staged kill = %#v, want E_INVARG", result)
		}
	})

	t.Run("committed kill invalidates reader", func(t *testing.T) {
		reader, killer := store.BeginSnapshot(0), store.BeginSnapshot(0)
		defer reader.Release()
		defer killer.Release()
		ctx.StoreTxn = reader
		if result := callTaskBuiltin("task_stack", ctx, args); result.IsError() || result.Val.Len() != 1 {
			t.Fatalf("task_stack before concurrent kill = %#v, want one frame", result)
		}
		// Give the reader its own end-of-slice write, as the runtime would.
		reader.StageTaskRow(ctx.TaskID, dbstore.TaskRow{Owner: ctx.Programmer, Status: dbstore.TaskRowSuspended})
		ctx.StoreTxn = killer
		if result := callTaskBuiltin("kill_task", ctx, args); result.IsError() {
			t.Fatalf("kill_task = %v", result.Error)
		}
		if errCode := killer.Commit(); errCode != types.E_NONE {
			t.Fatalf("killer Commit = %v", errCode)
		}
		if errCode := reader.Commit(); errCode != types.E_INVARG || !reader.ValidationFailed() {
			t.Fatalf("reader Commit = %v, validation failed = %v, want task-row conflict", errCode, reader.ValidationFailed())
		}
	})
}

func TestReview_IO_QueuedTasksSortOrder(t *testing.T) {
	ctx := newTaskBuiltinExecution()
	makeTestWizard(ctx.Context, nil)
	mgr := wireTestTaskManager(ctx)

	// Use large IDs unlikely to collide with other test tasks.
	const earlierID = int64(88801)
	const laterID = int64(88802)

	earlier := NewTask(earlierID, 1, 10000, 30)
	later := NewTask(laterID, 1, 10000, 30)

	earlier.VerbName = "review_earlier_verb"
	later.VerbName = "review_later_verb"

	mgr.RegisterTask(earlier)
	mgr.RegisterTask(later)
	earlier.SuspendSeconds(-1)
	later.SuspendSeconds(-1)
	// Give them clearly distinct start times. SuspendTask(-1) stamps the
	// indefinite-suspend sentinel onto StartTime, so override it AFTERWARDS to
	// exercise the ascending comparator with two distinct, finite start times.
	earlier.StartTime = time.Now().Add(-10 * time.Second)
	later.StartTime = time.Now()
	defer mgr.RemoveTask(earlierID)
	defer mgr.RemoveTask(laterID)

	res := callTaskBuiltin("queued_tasks", ctx, []types.Value{})
	if res.IsError() {
		t.Fatalf("queued_tasks() error: %v", res.Error)
	}

	list := res.Val
	if list.Type() != types.TYPE_LIST {
		t.Fatalf("expected list result, got %v", res.Val)
	}

	// Locate our two tasks in the result.
	earlierIdx, laterIdx := 0, 0
	for i := 1; i <= list.Len(); i++ {
		entry := list.Get(i)
		if entry.Type() != types.TYPE_LIST {
			continue
		}
		idVal := entry.Get(1)
		if idVal.Type() != types.TYPE_INT {
			continue
		}
		switch idVal.Int() {
		case earlierID:
			earlierIdx = i
		case laterID:
			laterIdx = i
		}
	}

	if earlierIdx == 0 || laterIdx == 0 {
		t.Fatalf("could not find both test tasks in queued_tasks() output (earlierIdx=%d laterIdx=%d)",
			earlierIdx, laterIdx)
	}

	// Ascending order: the older task must appear before the newer one.
	if earlierIdx > laterIdx {
		t.Fatalf(
			"CONFIRMED BUG (H4): queued_tasks() returned newer task at index %d before older task at index %d.\n"+
				"Cause: builtinQueuedTasks sorts with StartTime.After() (descending);\n"+
				"Toast returns tasks in ascending StartTime order (oldest first).\n"+
				"Fix: change After to Before in the sort.SliceStable call.",
			laterIdx, earlierIdx,
		)
	}
}

func TestReview_IO_QueuedTasksIndefiniteSuspendSortsLast(t *testing.T) {
	ctx := newTaskBuiltinExecution()
	makeTestWizard(ctx.Context, nil)
	mgr := wireTestTaskManager(ctx)

	const timedID = int64(88811)
	const indefID = int64(88812)

	timed := NewTask(timedID, 1, 10000, 30)
	indef := NewTask(indefID, 1, 10000, 30)

	timed.VerbName = "review_timed_verb"
	indef.VerbName = "review_indef_verb"

	mgr.RegisterTask(timed)
	mgr.RegisterTask(indef)

	// timed: a future-scheduled task (mirrors fork(100)). Finite start time.
	timed.StartTime = time.Now().Add(100 * time.Second)
	// indef: indefinite suspend() — SuspendTask(-1) stamps the far-future
	// IndefiniteSuspendStartTime sentinel onto StartTime.
	indef.SuspendSeconds(-1)
	timed.SetState(task.TaskSuspended)

	defer mgr.RemoveTask(timedID)
	defer mgr.RemoveTask(indefID)

	// Sanity: the indefinite suspend got the far-future sentinel and no wake
	// deadline (so the scheduler never auto-wakes it).
	if !indef.StartTime.Equal(task.IndefiniteSuspendStartTime) {
		t.Fatalf("indefinite-suspended task StartTime = %v, want sentinel %v",
			indef.StartTime, task.IndefiniteSuspendStartTime)
	}
	if indef.WakeDue(time.Now()) {
		t.Fatalf("indefinite-suspended task reported WakeDue=true; it must never auto-wake")
	}

	res := callTaskBuiltin("queued_tasks", ctx, []types.Value{})
	if res.IsError() {
		t.Fatalf("queued_tasks() error: %v", res.Error)
	}
	list := res.Val
	if list.Type() != types.TYPE_LIST {
		t.Fatalf("expected list result, got %v", res.Val)
	}

	timedIdx, indefIdx := 0, 0
	for i := 1; i <= list.Len(); i++ {
		entry := list.Get(i)
		if entry.Type() != types.TYPE_LIST {
			continue
		}
		idVal := entry.Get(1)
		if idVal.Type() != types.TYPE_INT {
			continue
		}
		switch idVal.Int() {
		case timedID:
			timedIdx = i
		case indefID:
			indefIdx = i
		}
	}

	if timedIdx == 0 || indefIdx == 0 {
		t.Fatalf("could not find both tasks in queued_tasks() (timedIdx=%d indefIdx=%d)", timedIdx, indefIdx)
	}
	if indefIdx < timedIdx {
		t.Fatalf("indefinite-suspended task sorted at %d BEFORE timed task at %d; "+
			"it must sort LAST (mirror Toast INTNUM_MAX start_tv)", indefIdx, timedIdx)
	}
}
