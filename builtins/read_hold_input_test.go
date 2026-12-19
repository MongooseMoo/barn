package builtins

import (
	"testing"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// Toast serves a read() task while hold-input is set: make_reading_task
// (tasks.cc:1362-1378) has no hold-input check, and run_ready_tasks
// (tasks.cc:1675-1677) dequeues DQ_FIRST while the queue is reading.

func TestBlockingReadUnderHoldInputReturnsHeldLine(t *testing.T) {
	ctx := newReadHTTPTestExecution(t, 2, 2, true, 41, 0)
	ctx.Session.setConnectionOption(7, nil, "hold-input", types.NewInt(1))
	if handled, _ := ctx.Session.HandleHeldInput(7, 7, "held before read", false); !handled {
		t.Fatal("hold-input did not hold the line")
	}

	result := builtinRead(ctx, []types.Value{types.NewObj(7)})

	if result.Flow != types.FlowNormal || result.Val.Type() != types.TYPE_STR || result.Val.Str() != "held before read" {
		t.Fatalf("read() under hold-input = %+v, want the held line", result)
	}
	if lines := ctx.Session.drainHeldCommands(7); len(lines) != 0 {
		t.Fatalf("held lines after read() = %q, want none", lines)
	}
}

func TestBlockingReadUnderHoldInputTakesNextLine(t *testing.T) {
	ctx := newReadHTTPTestExecution(t, 2, 2, true, 41, 0)
	configureTestHost(ctx.Session, func(h *Host) { h.TaskManager = competingReaders{tasks: []*task.State{ctx.Task}} })
	ctx.Session.setConnectionOption(7, nil, "hold-input", types.NewInt(1))

	if result := builtinRead(ctx, []types.Value{types.NewObj(7)}); result.Flow != types.FlowSuspend {
		t.Fatalf("read() under hold-input with nothing held = %+v, want suspend", result)
	}
	if handled, _ := ctx.Session.HandleHeldInput(7, 7, "for the reader", false); handled {
		t.Fatal("a line was held while a read() task waits for it")
	}
	if lines := ctx.Session.drainHeldCommands(7); len(lines) != 0 {
		t.Fatalf("held lines = %q, want none", lines)
	}
}
