package server

import (
	"reflect"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/command"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/types"
)

func TestInputBuiltinsUseConnectionQueue(t *testing.T) {
	store := dbstore.NewStore()
	addTestObject(t, store, 0, dbstore.FlagWizard)
	player := addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagProgrammer|dbstore.FlagWizard)
	controller := addTestObject(t, store, 3, dbstore.FlagUser|dbstore.FlagProgrammer|dbstore.FlagWizard)
	addTestObject(t, store, 4, dbstore.FlagProgrammer)
	store.AddVerb(0, dbstore.NewVerb([]string{"stale_implicit_read"}, player,
		dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
		dbstore.VerbArgs{This: "none", Prep: "none", That: "none"},
		[]string{`try read(); except (E_PERM) return 1268; endtry`}))

	rt := engine.NewRuntime(store)
	t.Cleanup(rt.Stop)
	processor := NewInputProcessor(store, rt)
	t.Cleanup(processor.Stop)
	cm := NewConnectionManager(7777)
	processor.SetConnectionManager(cm)
	configureTestBuiltinHost(rt.Session(), func(host *builtins.Host) {
		host.ConnManager = cm
		host.InputForcer = processor
	})
	connect := func(id types.ObjID) (*Connection, *recordingTransport) {
		transport := newRecordingTransport("input-builtin")
		conn := cm.NewConnectionFromTransport(transport)
		if err := cm.SwitchPlayer(types.ObjID(-conn.ID), id); err != nil {
			t.Fatal(err)
		}
		return conn, transport
	}
	conn, output := connect(player)
	controllerConn, controllerOutput := connect(controller)
	processor.Start()

	send := func(conn *Connection, line string) {
		t.Helper()
		done := make(chan struct{})
		processor.EnqueueInput(command.InputEvent{ConnID: conn.ID, Player: conn.GetPlayer(), Line: line, Done: done})
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatalf("input did not finish its first slice: %q", line)
		}
	}
	check := func(output *recordingTransport, want ...string) {
		t.Helper()
		if got := output.writtenLines(); !reflect.DeepEqual(got, want) {
			t.Fatalf("output = %q, want %q", got, want)
		}
	}

	send(conn, `eval force_input(player, "tail"); force_input(player, "front", 1); first = read(player, 1); second = read(player, 1); empty = read(player, 1); notify(player, "before flush"); force_input(player, "discard"); flush_input(player, 1); flush_input(player, 1); return {first, second, empty, read(player, 1)};`)
	want := []string{
		"before flush",
		">> Flushing the following pending input:",
		">>     discard",
		">> (Done flushing)",
		">> No pending input to flush...",
		`{1, {"front", "tail", 0, 0}}`,
	}
	check(output, want...)

	send(conn, `eval force_input(player, "#$#oob"); force_input(player, "#$\"#$#quoted"); line = read(player, 1); flush_input(player, 1); return line;`)
	want = append(want,
		">> Flushing the following pending input:",
		">>     #$#oob",
		">> (Done flushing)",
		`{1, "#$#quoted"}`,
	)
	check(output, want...)

	send(conn, `eval set_connection_option(player, "hold-input", 1); force_input(player, "held"); line = read(player, 1); force_input(player, "held discard"); flush_input(player); set_connection_option(player, "hold-input", 0); return {line, read(player, 1)};`)
	want = append(want, `{1, {"held", 0}}`)
	check(output, want...)

	send(conn, `eval set_task_perms(#4); try read(); except (E_PERM) return 1266; endtry`)
	want = append(want, "{1, 1266}")
	check(output, want...)

	stale, err := rt.RunServerVerbTask(0, "stale_implicit_read", nil, player)
	if err != nil || stale.IsError() || stale.Val.Int() != 1268 {
		t.Fatalf("stale implicit read = %+v, error = %v", stale, err)
	}

	send(conn, `eval return read();`)
	send(controllerConn, `eval try read(#2); except (E_INVARG) return 1267; endtry`)
	check(controllerOutput, "{1, 1267}")
	send(conn, "first reader still owns this line")
	want = append(want, `{1, "first reader still owns this line"}`)
	check(output, want...)
}
