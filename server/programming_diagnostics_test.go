package server

import (
	"reflect"
	"testing"

	"github.com/MongooseMoo/barn/command"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/types"
)

func TestInteractiveProgrammingKeepsOrderedDiagnosticsAndOldBody(t *testing.T) {
	store := dbstore.NewStore()
	player := addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagProgrammer)
	object := addTestObject(t, store, 3, 0)
	addTestVerb(store, object, "probe", "return 99;")
	runtime := engine.NewRuntime(store)
	t.Cleanup(runtime.Stop)
	processor := NewInputProcessor(store, runtime)
	cm := NewConnectionManager(0)
	processor.SetConnectionManager(cm)
	transport := newRecordingTransport("programming diagnostics")
	connection := cm.NewConnectionFromTransport(transport)
	t.Cleanup(connection.cancel)
	if err := cm.SwitchPlayer(types.ObjID(-connection.ID), player); err != nil {
		t.Fatalf("attach player: %v", err)
	}
	checkReaders := func() {
		t.Helper()
		if got := store.HistoryStats().Readers; got != 0 {
			t.Fatalf("programming left %d live snapshot registrations", got)
		}
	}
	start := func() {
		t.Helper()
		cmd := &command.ParsedCommand{Verb: ".program", Args: []string{"#3:probe"}}
		if !processor.executeBeforeDoCommandIntrinsic(connection, player, types.ObjNothing, cmd) || connection.programming == nil {
			t.Fatalf("programming session was not opened: %q", transport.writtenLines())
		}
		checkReaders()
	}
	start()
	for _, line := range []string{"break;", "continue;", "."} {
		if !processor.processProgrammingInput(connection, line, nil) {
			t.Fatal("programming input was not consumed")
		}
	}
	checkReaders()
	want := []string{`Now programming test:probe.  Use "." to end.`, "Line 1:  No enclosing loop for `break' statement", "Line 2:  No enclosing loop for `continue' statement", "2 error(s).", "Verb not programmed."}
	if got := transport.writtenLines(); !reflect.DeepEqual(got, want) {
		t.Fatalf("output = %q, want %q", got, want)
	}
	view, _, err := store.DirectTxn().FindVerb(object, "probe")
	if err != nil || !reflect.DeepEqual(view.Code, []string{"return 99;"}) || connection.programming != nil {
		t.Fatalf("failed programming changed body or retained mode: %+v, %v", view, err)
	}
	start()
	source := []string{"/*", "  .", ". ", "*/", "return 7;"}
	for _, line := range source {
		if !processor.processProgrammingInput(connection, line, nil) || connection.programming == nil {
			t.Fatalf("source line %q ended programming mode", line)
		}
	}
	processor.processProgrammingInput(connection, ".", nil)
	checkReaders()
	view, _, err = store.DirectTxn().FindVerb(object, "probe")
	if err != nil || connection.programming != nil || !reflect.DeepEqual(view.Code, source) {
		t.Fatalf("valid retry was not stored: %+v, %v", view, err)
	}
}

func TestProgrammingRequiresCurrentVerbAuthority(t *testing.T) {
	store := dbstore.NewStore()
	owner := addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagProgrammer)
	target := addTestObject(t, store, 3, 0)
	reader := addTestObject(t, store, 4, dbstore.FlagUser|dbstore.FlagProgrammer)
	visitor := addTestObject(t, store, 5, dbstore.FlagUser)
	addTestVerb(store, target, "probe", "return 99;")
	runtime := engine.NewRuntime(store)
	t.Cleanup(runtime.Stop)
	processor := NewInputProcessor(store, runtime)
	transport := newRecordingTransport("programming authority")
	conn := NewConnection(1, transport)
	t.Cleanup(conn.cancel)
	cmd := &command.ParsedCommand{Verb: ".pr", Args: []string{"#3:probe"}}
	conn.SetPlayer(visitor)
	if processor.executeBeforeDoCommandIntrinsic(conn, visitor, types.ObjNothing, cmd) || conn.programming != nil {
		t.Fatal("non-programmer entered the programming intrinsic")
	}
	conn.SetPlayer(reader)
	if !processor.executeBeforeDoCommandIntrinsic(conn, reader, types.ObjNothing, cmd) || conn.programming != nil {
		t.Fatal("programmer without verb write authority entered programming mode")
	}
	conn.SetPlayer(owner)
	if !processor.executeBeforeDoCommandIntrinsic(conn, owner, types.ObjNothing, cmd) || conn.programming == nil {
		t.Fatal("verb owner could not enter programming mode")
	}
	processor.processProgrammingInput(conn, "return 7;", nil)
	if code := store.DirectTxn().SetObjectFlag(owner, dbstore.FlagProgrammer, false); code != types.E_NONE {
		t.Fatal(code)
	}
	processor.processProgrammingInput(conn, ".", nil)
	view, err := store.DirectTxn().FindVerbOnObject(target, "probe")
	if err != nil || !reflect.DeepEqual(view.Code, []string{"return 99;"}) || conn.programming != nil {
		t.Fatalf("programming after permission revocation: %+v, %v", view, err)
	}
	if got := transport.writtenLines(); !reflect.DeepEqual(got, []string{"Permission denied.", `Now programming test:probe.  Use "." to end.`, "Permission denied."}) {
		t.Fatalf("permission responses = %q", got)
	}
}

func TestProgrammingDiscardsOversizedSource(t *testing.T) {
	store := dbstore.NewStore()
	player := addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagProgrammer)
	target := addTestObject(t, store, 3, 0)
	addTestVerb(store, target, "probe", "return 99;")
	runtime := engine.NewRuntime(store)
	t.Cleanup(runtime.Stop)
	processor := NewInputProcessor(store, runtime)
	transport := newRecordingTransport("programming limit")
	conn := NewConnection(1, transport)
	t.Cleanup(conn.cancel)
	conn.SetPlayer(player)
	processor.startProgrammingMode(conn, player, types.ObjNothing, "#3:probe", nil)
	for i := 0; i <= maxProgrammingLines; i++ {
		if !processor.processProgrammingInput(conn, "", nil) {
			t.Fatal("programming source escaped the session")
		}
	}
	if conn.programming == nil || !conn.programming.Overflow || len(conn.programming.Lines) != 0 {
		t.Fatal("over-limit buffer was retained")
	}
	if !processor.processProgrammingInput(conn, "return 7;", nil) || !processor.processProgrammingInput(conn, ".", nil) || conn.programming != nil {
		t.Fatal("oversized submission did not discard lines through the terminator")
	}
	view, err := store.DirectTxn().FindVerbOnObject(target, "probe")
	if err != nil || !reflect.DeepEqual(view.Code, []string{"return 99;"}) {
		t.Fatalf("oversized submission changed body: %+v, %v", view, err)
	}
	if got := transport.writtenLines(); !reflect.DeepEqual(got, []string{`Now programming test:probe.  Use "." to end.`, "Programming source limit exceeded"}) {
		t.Fatalf("limit responses = %q", got)
	}
}

func TestProgrammingCommitValidatesProtectionOption(t *testing.T) {
	store := dbstore.NewStore()
	system := addTestObject(t, store, 0, dbstore.FlagWizard)
	owner := addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagProgrammer)
	target := addTestObject(t, store, 3, 0)
	options := addTestObject(t, store, 4, 0)
	addTestVerb(store, target, "probe", "return 99;")
	live := store.DirectTxn()
	if code := live.DefineProperty(system, "server_options", dbstore.NewProperty(types.NewObj(options), system, dbstore.PropRead, false, true)); code != types.E_NONE {
		t.Fatal(code)
	}
	tx := store.BeginSnapshot(0)
	defer tx.Release()
	if code := checkProgrammingTarget(tx, owner, target, "probe"); code != types.E_NONE {
		t.Fatalf("initial authorization: %v", code)
	}
	if code := tx.SetVerbCode(target, "probe", []string{"return 7;"}); code != types.E_NONE {
		t.Fatal(code)
	}
	if code := live.DefineProperty(options, "protect_set_verb_code", dbstore.NewProperty(types.NewInt(1), system, dbstore.PropRead, false, true)); code != types.E_NONE {
		t.Fatal(code)
	}
	if code := tx.Commit(); code == types.E_NONE {
		t.Fatal("commit published source after protection was enabled")
	}
	current := store.BeginSnapshot(0)
	defer current.Release()
	if code := checkProgrammingTarget(current, owner, target, "probe"); code != types.E_PERM {
		t.Fatalf("authorization after protection was enabled: %v", code)
	}
	view, err := live.FindVerbOnObject(target, "probe")
	if err != nil || !reflect.DeepEqual(view.Code, []string{"return 99;"}) {
		t.Fatalf("protection change failed to preserve body: %+v, %v", view, err)
	}
}

func TestProgrammingCommitRejectsSessionClearedByPlayerSwitch(t *testing.T) {
	store := dbstore.NewStore()
	player := addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagProgrammer)
	target := addTestObject(t, store, 3, 0)
	other := addTestObject(t, store, 4, dbstore.FlagUser)
	addTestVerb(store, target, "probe", "return 99;")
	runtime := engine.NewRuntime(store)
	t.Cleanup(runtime.Stop)
	processor := NewInputProcessor(store, runtime)
	cm := NewConnectionManager(0)
	processor.SetConnectionManager(cm)
	conn := cm.NewConnectionFromTransport(newRecordingTransport("programming identity"))
	t.Cleanup(conn.cancel)
	if err := cm.SwitchPlayer(types.ObjID(-conn.ID), player); err != nil {
		t.Fatalf("attach player: %v", err)
	}
	processor.startProgrammingMode(conn, player, types.ObjNothing, "#3:probe", nil)
	mode := conn.programming
	if mode == nil {
		t.Fatal("programming session was not opened")
	}
	tx := store.BeginSnapshot(0)
	defer tx.Release()
	if code := checkProgrammingTarget(tx, player, target, "probe"); code != types.E_NONE {
		t.Fatal(code)
	}
	if code := tx.SetVerbCode(target, "probe", []string{"return 7;"}); code != types.E_NONE {
		t.Fatal(code)
	}
	if err := cm.SwitchPlayer(player, other); err != nil {
		t.Fatalf("switch to the other player: %v", err)
	}
	if err := cm.SwitchPlayer(other, player); err != nil {
		t.Fatalf("switch back to the player: %v", err)
	}
	if code := processor.commitProgramming(conn, mode, tx); code != types.E_INTRPT {
		t.Fatalf("commit after player switch = %v, want E_INTRPT", code)
	}
	view, err := store.DirectTxn().FindVerbOnObject(target, "probe")
	if err != nil || !reflect.DeepEqual(view.Code, []string{"return 99;"}) {
		t.Fatalf("player switch failed to preserve body: %+v, %v", view, err)
	}
}
