package builtins

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

type queuedTasksHost struct {
	taskManagerStub
	tasks []*task.State
}

func (m queuedTasksHost) GetQueuedTasks(*types.ObjID) []*task.State { return m.tasks }

func TestQueueInfoOwners(t *testing.T) {
	ctx := ctxWithConnManager(&stubConnManager{conn: &stubConn{id: 7}})
	ctx.Player = 9
	fork := task.NewState(10, 2, 1000, 1)
	fork.Status, fork.Kind = task.TaskQueued, task.TaskForked
	wait := task.NewState(11, 2, 1000, 1)
	wait.Status = task.TaskSuspended
	configureTestHost(ctx.Session, func(host *Host) {
		host.TaskManager = queuedTasksHost{tasks: []*task.State{
			fork, wait, task.NewState(12, 7, 1000, 1), suspendedHTTPWaiter(33).task,
		}}
	})
	got := builtinQueueInfo(ctx, nil)
	if !got.IsNormal() || !got.Val.Equal(types.NewObjectList([]types.ObjID{7, 2})) {
		t.Fatalf("queue owners = %v, want connected #7 and offline #2 once each", got)
	}
}

func TestQueueInfoExcludesStagedKill(t *testing.T) {
	const owner types.ObjID = 7
	ctx := newTestExecution()
	ctx.Programmer = owner
	ctx.Store = dbstore.NewStore()
	ctx.Store.PutTaskRow(10, dbstore.TaskRow{Owner: owner, Status: dbstore.TaskRowSuspended})
	ctx.StoreTxn = ctx.Store.BeginSnapshot(0)
	defer ctx.StoreTxn.Release()
	configureTestHost(ctx.Session, func(host *Host) {
		host.TaskManager = queuedTasksHost{tasks: []*task.State{
			task.NewState(10, owner, 1000, 1),
			task.NewState(11, owner, 1000, 1),
			task.NewState(12, owner+1, 1000, 1),
		}}
	})
	if result := builtinKillTask(ctx, []types.Value{types.NewInt(10)}); result.IsError() {
		t.Fatalf("stage kill: %v", result.Error)
	}
	result := builtinQueueInfo(ctx, []types.Value{types.NewObj(owner)})
	if !result.IsNormal() || result.Val.Type() != types.TYPE_INT || result.Val.Int() != 1 {
		t.Fatalf("queue_info after staged kill = %v, want 1", result)
	}
}

func TestQueueInfoLeavesOutReaderWithStagedKill(t *testing.T) {
	const player types.ObjID = 7
	ctx := ctxWithConnManager(&stubConnManager{conn: &stubConn{id: int64(player)}})
	setProgrammerWizard(ctx.Context, true)
	reader := suspendedHTTPWaiter(33).task
	configureTestHost(ctx.Session, func(host *Host) { host.TaskManager = queuedTasksHost{} })
	if _, complete := ctx.Session.prepareHTTPRead(player, int64(player), "request", reader); complete {
		t.Fatal("HTTP read unexpectedly completed")
	}
	ctx.Store.PutTaskRow(reader.ID, dbstore.TaskRow{Owner: player, Status: dbstore.TaskRowSuspended})
	ctx.StoreTxn = ctx.Store.BeginSnapshot(0)
	defer ctx.StoreTxn.Release()
	if result := builtinKillTask(ctx, []types.Value{types.NewInt(reader.ID)}); result.IsError() {
		t.Fatalf("stage kill: %v", result.Error)
	}
	info := builtinQueueInfo(ctx, []types.Value{types.NewObj(player)}).Val
	for key, want := range map[string]types.Value{"reading": types.NewBool(false), "parsing": types.NewBool(false), "reading_task_id": types.NewInt(0)} {
		if got, _ := info.MapGet(types.NewStr(key)); !got.Equal(want) {
			t.Errorf("queue_info %s = %v after the kill, want %v", key, got, want)
		}
	}
}

func TestQueueInfoReportsLastInputTaskID(t *testing.T) {
	ctx := ctxWithConnManager(&stubConnManager{conn: &stubConn{id: 7, lastInputTaskID: 913}})
	setProgrammerWizard(ctx.Context, true)
	ctx.Player = 2
	wireTestTaskHost(ctx)
	result := admitTestBuiltin("queue_info", ctx, []types.Value{types.NewObj(2)})
	if !result.IsNormal() {
		t.Fatal(result.Error)
	}
	got, ok := result.Val.MapGet(types.NewStr("last_input_task_id"))
	if !ok || got.Type() != types.TYPE_INT || got.Int() != 913 {
		t.Fatalf("queue_info last_input_task_id = %v, %t; want 913", got, ok)
	}
}

func TestQueueInfoPublicCountAndHTTPReaderVisibility(t *testing.T) {
	const player types.ObjID = 7
	ctx := ctxWithConnManager(&stubConnManager{conn: &stubConn{id: int64(player)}})
	ctx.Programmer = 4
	reader := suspendedHTTPWaiter(33).task
	configureTestHost(ctx.Session, func(host *Host) {
		host.TaskManager = queuedTasksHost{tasks: []*task.State{task.NewState(22, player, 1000, 1), reader}}
	})
	get := func() types.Value {
		t.Helper()
		result := admitTestBuiltin("queue_info", ctx, []types.Value{types.NewObj(player)})
		if result.IsError() {
			t.Fatalf("queue_info: %v", result.Error)
		}
		return result.Val
	}
	if _, complete := ctx.Session.prepareHTTPRead(player, int64(player), "request", reader); complete {
		t.Fatal("HTTP read unexpectedly completed")
	}
	if got := get(); got.Type() != types.TYPE_INT || got.Int() != 1 {
		t.Fatalf("ordinary programmer received %v, want public count 1", got)
	}
	setProgrammerWizard(ctx.Context, true)
	assertReading := func(reading bool, id int64) {
		t.Helper()
		info := get()
		for _, check := range []struct {
			key  string
			want types.Value
		}{
			{"parsing", types.NewBool(reading)},
			{"reading", types.NewBool(reading)},
			{"reading_task_id", types.NewInt(id)},
		} {
			got, exists := info.MapGet(types.NewStr(check.key))
			if !exists || got.Type() != check.want.Type() || !got.Equal(check.want) {
				t.Errorf("%s = %v (%v), want %v", check.key, got, exists, check.want)
			}
		}
	}
	assertReading(true, reader.ID)
	reader.Kill()
	assertReading(false, 0)
}
