package server

import (
	"strings"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/command"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// Toast's force_input enqueues without the flush-command check (tasks.cc
// bf_force_input, enqueue_input_task), and dequeue_input_task strips the
// in-band quote prefix from a held line (tasks.cc:587-593).
func TestForceInputUnderHoldInputIsReadUnquotedAndNeverFlushes(t *testing.T) {
	store := dbstore.NewStore()
	addTestObject(t, store, 0, dbstore.FlagWizard)
	player := addTestObject(t, store, 424246, dbstore.FlagUser|dbstore.FlagWizard)

	rt := engine.NewRuntime(store)
	t.Cleanup(rt.Stop)
	processor := NewInputProcessor(store, rt)
	cm := NewConnectionManager(7777)
	processor.SetConnectionManager(cm)
	configureTestBuiltinHost(rt.Session(), func(host *builtins.Host) {
		host.ConnManager = cm
		host.InputForcer = processor
	})
	t.Cleanup(processor.Stop)
	transport := newRecordingTransport("client")
	conn := cm.NewConnectionFromTransport(transport)
	if err := cm.SwitchPlayer(types.ObjID(-conn.ID), player); err != nil {
		t.Fatalf("switch player: %v", err)
	}

	ctx := task.NewContext()
	ctx.Player = player
	ctx.Programmer = player
	ctx.Store = store
	execution := rt.Session().NewExecution(ctx, nil)
	call := func(name string, args ...types.Value) types.Result {
		t.Helper()
		result, ok := rt.Session().CallByNameWithExecution(name, execution, args)
		if !ok || result.IsError() {
			t.Fatalf("%s: ok=%v result=%+v", name, ok, result)
		}
		return result
	}
	call("set_connection_option", types.NewObj(player), types.NewStr("flush-command"), types.NewStr(".flush"))
	call("set_connection_option", types.NewObj(player), types.NewStr("hold-input"), types.NewInt(1))

	processor.ForceInput(player, "#$\"quoted", false, nil)
	processor.ForceInput(player, ".flush", false, nil)

	for _, want := range []string{"quoted", ".flush"} {
		got := call("read", types.NewObj(player), types.NewInt(1)).Val
		if got.Type() != types.TYPE_STR || got.Str() != want {
			t.Fatalf("read(player, 1) = %v, want %q", got, want)
		}
	}
	if got := call("read", types.NewObj(player), types.NewInt(1)).Val; got.Type() != types.TYPE_INT || got.Int() != 0 {
		t.Fatalf("read(player, 1) after both lines = %v, want 0", got)
	}
	for _, line := range transport.writtenLines() {
		if strings.HasPrefix(line, ">>") {
			t.Fatalf("forced flush command reported %q", transport.writtenLines())
		}
	}
}

// A forced line that is not held (hold-input off, or a read() task waiting
// for it) still joins the input queue; Toast never treats it as the flush
// command, which only new_input_task checks (tasks.cc:1170-1180).
func TestForcedFlushCommandIsNotAFlush(t *testing.T) {
	store := dbstore.NewStore()
	addTestObject(t, store, 0, dbstore.FlagWizard)
	player := addTestObject(t, store, 424247, dbstore.FlagUser|dbstore.FlagWizard)

	rt := engine.NewRuntime(store)
	t.Cleanup(rt.Stop)
	processor := NewInputProcessor(store, rt)
	cm := NewConnectionManager(7777)
	processor.SetConnectionManager(cm)
	setTestConnectionManager(rt.Session(), cm)
	transport := newRecordingTransport("client")
	conn := cm.NewConnectionFromTransport(transport)
	if err := cm.SwitchPlayer(types.ObjID(-conn.ID), player); err != nil {
		t.Fatalf("switch player: %v", err)
	}

	ctx := task.NewContext()
	ctx.Player = player
	ctx.Programmer = player
	ctx.Store = store
	execution := rt.Session().NewExecution(ctx, nil)
	if result, ok := rt.Session().CallByNameWithExecution("set_connection_option", execution, []types.Value{
		types.NewObj(player), types.NewStr("flush-command"), types.NewStr(".flush"),
	}); !ok || result.IsError() {
		t.Fatalf("set flush-command: ok=%v result=%+v", ok, result)
	}

	processor.ForceInput(player, ".flush", false, nil)
	var forced command.InputEvent
	for forced.Line != ".flush" {
		select {
		case forced = <-processor.inputQueue:
		case <-time.After(time.Second):
			t.Fatalf("forced line was not queued; output %q", transport.writtenLines())
		}
	}
	processor.processInput(forced)

	for _, line := range transport.writtenLines() {
		if strings.HasPrefix(line, ">>") {
			t.Fatalf("forced flush command was run as a flush: %q", transport.writtenLines())
		}
	}
}
