package server

import (
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/command"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/types"
)

// loginMessageSetup returns a manager whose listener #10 has its own
// server_options object, #11.
func loginMessageSetup(t *testing.T, options map[string]types.Value) (*InputProcessor, *ConnectionManager, *dbstore.Store) {
	t.Helper()
	store := dbstore.NewStore()
	addTestObject(t, store, 0, dbstore.FlagWizard)
	addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
	addTestObject(t, store, 10, dbstore.FlagWizard)
	addTestObject(t, store, 11, 0)
	define := func(object types.ObjID, name string, value types.Value) {
		if errCode := store.DirectTxn().DefineProperty(object, name, dbstore.NewProperty(value, 2, dbstore.PropRead, false, true)); errCode != types.E_NONE {
			t.Fatalf("define #%d.%s: %v", object, name, errCode)
		}
	}
	define(10, "server_options", types.NewObj(11))
	for name, value := range options {
		define(11, name, value)
	}
	rt := engine.NewRuntime(store)
	t.Cleanup(rt.Stop)
	processor := NewInputProcessor(store, rt)
	cm := NewConnectionManager(7777)
	processor.SetConnectionManager(cm)
	setTestConnectionManager(rt.Session(), cm)
	return processor, cm, store
}

// Toast's send_message (server.cc) reads each login message from the
// listener's server options: a string is one line, a list sends its strings,
// any other value sends nothing, and only a missing option uses the default.
func TestLoginMessagesUseListenerOptions(t *testing.T) {
	list := types.NewList([]types.Value{types.NewStr("one"), types.NewInt(2), types.NewStr("three")})
	for _, test := range []struct {
		name    string
		value   types.Value // None leaves the option undefined
		print   bool
		want    []string
		missing bool
	}{
		{name: "missing", missing: true, print: true},
		{name: "string", value: types.NewStr("hello"), print: true, want: []string{"hello"}},
		{name: "empty string", value: types.NewStr(""), print: true, want: []string{""}},
		{name: "list", value: list, print: true, want: []string{"one", "three"}},
		{name: "integer", value: types.NewInt(1), print: true},
		{name: "listener prints no messages", value: types.NewStr("hello")},
	} {
		t.Run(test.name, func(t *testing.T) {
			options := map[string]types.Value{}
			if !test.missing {
				for _, name := range []string{"connect_msg", "create_msg", "redirect_from_msg", "redirect_to_msg"} {
					options[name] = test.value
				}
			}
			want := func(fallback string) []string {
				if test.missing {
					return []string{fallback}
				}
				return test.want
			}
			processor, cm, store := loginMessageSetup(t, options)
			login := func(created bool) *recordingTransport {
				transport := newRecordingTransport("client")
				conn := cm.NewConnectionFromTransport(transport)
				t.Cleanup(conn.cancel)
				conn.SetListener(10, 7789, test.print)
				processor.loginPlayer(conn, 2, created)
				return transport
			}
			check := func(what string, transport *recordingTransport, want []string) {
				t.Helper()
				if got := transport.writtenLines(); !slices.Equal(got, want) {
					t.Errorf("%s output = %q, want %q", what, got, want)
				}
			}
			first := login(false)
			check("login", first, want("*** Connected ***"))
			second := login(false)
			check("old connection", first, append(want("*** Connected ***"), want("*** Redirecting connection to new port ***")...))
			check("new connection", second, want("*** Redirecting old connection to this port ***"))

			addTestObject(t, store, 3, dbstore.FlagUser)
			transport := newRecordingTransport("client")
			conn := cm.NewConnectionFromTransport(transport)
			t.Cleanup(conn.cancel)
			conn.SetListener(10, 7789, test.print)
			processor.loginPlayer(conn, 3, true)
			check("new player", transport, want("*** Created ***"))
		})
	}
}

// The hook's task reports its own error; the player must see it once.
func TestFailedLoginHookSendsOneTraceback(t *testing.T) {
	processor, _, store := loginMessageSetup(t, nil)
	store.AddVerb(10, dbstore.NewVerb([]string{"user_connected"}, 2, dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "this"}, []string{"return 1 / 0;"}))
	sent := 0
	processor.runtime.SetTracebackSender(func(types.ObjID, types.Result, *metrics.Command) { sent++ })
	processor.callUserHook(10, "user_connected", 2)
	if sent != 1 {
		t.Fatalf("player was sent %d tracebacks, want 1", sent)
	}
}

// Toast reads player_huh with server_int_option, so only a nonzero integer
// moves huh from the room to the player.
func TestPlayerHuhOptionNeedsAnInteger(t *testing.T) {
	for _, test := range []struct {
		value types.Value
		want  string
	}{
		{types.NewInt(1), "player huh"},
		{types.NewInt(0), "room huh"},
		{types.NewStr("yes"), "room huh"},
		{types.NewList([]types.Value{types.NewInt(1)}), "room huh"},
		{types.NewFloat(1), "room huh"},
	} {
		store := dbstore.NewStore()
		addTestObject(t, store, 0, dbstore.FlagWizard)
		addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
		addTestObject(t, store, 5, 0)
		if errCode := store.DirectTxn().MoveObject(2, 5, 0); errCode != types.E_NONE {
			t.Fatal(errCode)
		}
		for name, value := range map[string]types.Value{"server_options": types.NewObj(0), "player_huh": test.value} {
			if errCode := store.DirectTxn().DefineProperty(0, name, dbstore.NewProperty(value, 2, dbstore.PropRead, false, true)); errCode != types.E_NONE {
				t.Fatal(errCode)
			}
		}
		addTestVerb(store, 2, "huh", `notify(player, "player huh");`)
		addTestVerb(store, 5, "huh", `notify(player, "room huh");`)
		rt := engine.NewRuntime(store)
		processor := NewInputProcessor(store, rt)
		cm := NewConnectionManager(7777)
		processor.SetConnectionManager(cm)
		setTestConnectionManager(rt.Session(), cm)
		transport := newRecordingTransport("client")
		conn := cm.NewConnectionFromTransport(transport)
		if err := cm.SwitchPlayer(types.ObjID(-conn.ID), 2); err != nil {
			t.Fatal(err)
		}
		processor.processInput(command.InputEvent{ConnID: conn.ID, Player: 2, Line: "nosuchcommand"})
		if got := transport.writtenLines(); !slices.Equal(got, []string{test.want}) {
			t.Errorf("player_huh = %s: output %q, want %q", test.value, got, test.want)
		}
		conn.cancel()
		rt.Stop()
	}
}
