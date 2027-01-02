package server

import (
	"slices"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/command"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/types"
)

// Cross the 10,000-tick commit threshold with ample foreground budget left.
const spendInputTicks = "start = ticks_left(); while (start - ticks_left() < 12000) endwhile"

// Feed the worker's input handler the pasted lines without pumping the
// scheduler between them. A spurious suspension then fails deterministically,
// even when a fast scheduler would normally finish the task before the next line.
func TestInputOrderAtYin(t *testing.T) {
	for _, stage := range []string{"do_login_command", "user_connected", "do_command", "movement"} {
		t.Run(stage, func(t *testing.T) {
			store := dbstore.NewStore()
			addTestObject(t, store, 0, dbstore.FlagWizard)
			player := addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
			body := func(name, tail string) []string {
				if name != stage {
					return []string{tail}
				}
				return []string{spendInputTicks, "yin();", tail}
			}
			addTestVerb(store, 0, "do_login_command", body("do_login_command", "return #2;")...)
			addTestVerb(store, 0, "user_connected", body("user_connected", `notify(player, "welcome");`)...)
			addTestVerb(store, 0, "do_command", body("do_command", "return 0;")...)
			store.AddVerb(player, dbstore.NewVerb([]string{"up", "down", "look"}, player,
				dbstore.VerbRead|dbstore.VerbExecute,
				dbstore.VerbArgs{This: "none", Prep: "none", That: "none"},
				body("movement", "notify(player, verb);")))

			rt := engine.NewRuntime(store)
			defer rt.Stop()
			p := NewInputProcessor(store, rt)
			cm := NewConnectionManager(7777)
			p.SetConnectionManager(cm)
			setTestConnectionManager(rt.Session(), cm)
			transport := newRecordingTransport("client")
			conn := cm.NewConnectionFromTransport(transport)
			defer conn.Close()
			lines := []string{"guest", "up", "down", "up", "down", "up", "down", "look", "look"}
			worker := rt.NewCommandWorker()
			defer worker.Close()
			for _, line := range lines {
				p.processInputOnWorker(takenInput{InputEvent: command.InputEvent{ConnID: conn.ID, Line: line}}, worker)
			}
			want := append([]string{"*** Connected ***", "welcome"}, lines[1:]...)
			if got := transport.writtenLines(); !slices.Equal(got, want) {
				t.Fatalf("output = %q, want %q", got, want)
			}
		})
	}
}

// The first reply must run the reader through its next read before the
// second reply can be mistaken for a new login command.
func TestInputYinBetweenReads(t *testing.T) {
	p, conn, _ := loginTestSetup(t, []string{
		"first = read();",
		spendInputTicks,
		"yin();",
		"second = read();",
		`if (first == "one" && second == "two")`,
		"  switch_player(player, #2);",
		"endif",
	})
	for _, line := range []string{"connect", "one", "two"} {
		p.processInput(command.InputEvent{ConnID: conn.ID, Line: line})
	}
	if got := conn.GetPlayer(); got != 2 {
		t.Fatalf("player after two reads = #%d, want #2", got)
	}
}

func TestInputYinBelowMinimumReleasesInput(t *testing.T) {
	p, conn, _ := loginTestSetup(t, []string{spendInputTicks, "yin(0, start);", "return #2;"})
	p.processInput(command.InputEvent{ConnID: conn.ID, Line: "guest"})
	login := p.runtime.GetTask(conn.LastInputTaskID())
	if login == nil || login.SuspendGeneration() != 1 || conn.IsLoggedIn() {
		t.Fatal("yin below its tick minimum must suspend before the login returns")
	}
}

// A command whose slice has run long enough that yin() yields it for 0
// seconds must resume through the server's own dispatch loop with no further
// input, as Toast resumes a suspend(0) task on its next scheduler pass.
func TestYieldedCommandResumesWithoutFurtherInput(t *testing.T) {
	store := dbstore.NewStore()
	addTestObject(t, store, 0, dbstore.FlagWizard)
	player := addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagProgrammer|dbstore.FlagWizard)
	store.AddVerb(player, dbstore.NewVerb([]string{"spin"}, player,
		dbstore.VerbRead|dbstore.VerbExecute,
		dbstore.VerbArgs{This: "none", Prep: "none", That: "none"},
		[]string{
			spendInputTicks,
			"yin(0, start);",
			`notify(player, "after yin");`,
		}))
	rt := engine.NewRuntime(store)
	defer rt.Stop()
	processor := NewInputProcessor(store, rt)
	defer processor.Stop()
	cm := NewConnectionManager(7777)
	processor.SetConnectionManager(cm)
	setTestConnectionManager(rt.Session(), cm)
	transport := newRecordingTransport("client")
	conn := cm.NewConnectionFromTransport(transport)
	if err := cm.SwitchPlayer(types.ObjID(-conn.ID), player); err != nil {
		t.Fatal(err)
	}
	// scripts/bench_players.py's completion probe: an out-of-band command forks
	// a task that yields while the connection's last input task is alive.
	store.AddVerb(0, dbstore.NewVerb([]string{"do_out_of_band_command"}, player,
		dbstore.VerbRead|dbstore.VerbExecute,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "this"},
		[]string{
			`input_task = queue_info(player)["last_input_task_id"];`,
			"fork (0)",
			"while (input_task > 0 && typeof(`task_stack(input_task) ! E_INVARG') == LIST)",
			"suspend(0);",
			"endwhile",
			`notify(player, "probe done");`,
			"endfork",
		}))
	processor.Start()

	done := make(chan struct{})
	processor.EnqueueInput(command.InputEvent{ConnID: conn.ID, Player: player, Line: "spin", Done: done})
	processor.EnqueueInput(command.InputEvent{ConnID: conn.ID, Player: player, Line: "#$#probe"})
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("command's first slice did not return")
	}
	waitForOutput(t, transport, "after yin")
}

// A line that arrives after a login logs its connection in is a command, even
// when the login finished in a slice that resumed after yin() yielded it.
// Toast picks do_command_task or do_login_task when the queued line runs, from
// the connection's player at that moment (tasks.cc run_ready_tasks), not when
// the line was read.
func TestLineAfterYieldedLoginIsACommand(t *testing.T) {
	store := dbstore.NewStore()
	addTestObject(t, store, 0, dbstore.FlagWizard)
	player := addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagProgrammer|dbstore.FlagWizard)
	store.AddVerb(0, dbstore.NewVerb([]string{"do_login_command"}, player,
		dbstore.VerbRead|dbstore.VerbExecute,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "this"},
		[]string{
			`if (args == {"connect"})`,
			spendInputTicks,
			"yin(0, start);",
			"switch_player(player, #2);",
			"endif",
			"return 0;",
		}))
	store.AddVerb(player, dbstore.NewVerb([]string{"ping"}, player,
		dbstore.VerbRead|dbstore.VerbExecute,
		dbstore.VerbArgs{This: "none", Prep: "none", That: "none"},
		[]string{`notify(player, "pong");`}))
	rt := engine.NewRuntime(store)
	defer rt.Stop()
	processor := NewInputProcessor(store, rt)
	defer processor.Stop()
	cm := NewConnectionManager(7777)
	processor.SetConnectionManager(cm)
	setTestConnectionManager(rt.Session(), cm)
	processor.Start()
	transport := newRecordingTransport("client")
	conn := cm.NewConnectionFromTransport(transport)
	go processor.HandleConnection(conn)
	defer transport.Close()

	transport.readLine <- "connect"
	deadline := time.Now().Add(5 * time.Second)
	for !conn.IsLoggedIn() {
		if time.Now().After(deadline) {
			t.Fatal("yielded login never switched the connection to its player")
		}
		time.Sleep(time.Millisecond)
	}
	transport.readLine <- "ping"
	waitForOutput(t, transport, "pong")
}

// switch_player() connects the player for connected_players(), as Toast's
// player_switched sets connection_time: a Mongoose login that read() its
// username and password suspended, so loginPlayer never runs for it.
func TestSwitchPlayerConnectsForConnectedPlayers(t *testing.T) {
	store := dbstore.NewStore()
	addTestObject(t, store, 0, dbstore.FlagWizard)
	player := addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagProgrammer|dbstore.FlagWizard)
	cm := NewConnectionManager(7777)
	conn := cm.NewConnectionFromTransport(newRecordingTransport("client"))
	if err := cm.SwitchPlayer(types.ObjID(-conn.ID), player); err != nil {
		t.Fatal(err)
	}
	if got := cm.ConnectedPlayers(false); !slices.Contains(got, player) {
		t.Fatalf("connected_players() = %v, want it to include #%d", got, player)
	}
}

func waitForOutput(t *testing.T, transport *recordingTransport, line string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !slices.Contains(transport.writtenLines(), line) {
		if time.Now().After(deadline) {
			t.Fatalf("no %q; output = %q", line, transport.writtenLines())
		}
		time.Sleep(time.Millisecond)
	}
}
