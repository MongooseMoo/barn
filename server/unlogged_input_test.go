package server

import (
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/types"
)

// The login task for the empty connect line leaves lines behind and boots its
// own connection. ToastStunt gives the same logs (conformance
// server/unlogged_input_after_close.yaml).
func TestUnloggedLinesRunAfterTheConnectionCloses(t *testing.T) {
	for _, test := range []struct{ name, connect, want string }{
		{
			name:    "login and out-of-band lines",
			connect: `force_input(player, "one"); force_input(player, "#$#two"); boot_player(player);`,
			want:    `{{"closed", 0}, {"login", "one"}, {"oob", "#$#two"}}`,
		},
		{
			name:    "a login that no connection is left for",
			connect: `force_input(player, "#2"); force_input(player, "one"); boot_player(player);`,
			want:    `{{"closed", 0}, {"login", "#2"}, {"login", "one"}}`,
		},
		{
			name:    "a login by the task that boots its connection",
			connect: `force_input(player, "one"); boot_player(player); return #2;`,
			want:    `{{"connected"}, {"closed", 1}, {"command", "one"}}`,
		},
		{
			name:    "hold-input stays on",
			connect: `set_connection_option(player, "hold-input", 1); force_input(player, "one"); force_input(player, "#$#two"); boot_player(player);`,
			want:    `{{"closed", 0}, {"oob", "#$#two"}}`,
		},
		{
			name:    "a reader takes them and then gets E_INVARG",
			connect: "force_input(player, \"one\"); boot_player(player); #0:note(\"read\", read(player)); #0:note(\"read\", `read(player) ! ANY');",
			want:    `{{"closed", 0}, {"read", "one"}, {"read", E_INVARG}}`,
		},
		{
			name:    "read_http takes them as well",
			connect: "force_input(player, \"GET /a HTTP/1.1~0D~0A\"); force_input(player, \"~0D~0A\"); force_input(player, \"GET /b HTTP/1.1~0D~0A\"); boot_player(player); #0:note(\"read\", read_http(\"request\", player)[\"uri\"]); #0:note(\"read\", `read_http(\"request\", player) ! ANY');",
			want:    `{{"closed", 0}, {"read", "/a"}, {"read", E_INVARG}}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := dbstore.NewStore()
			addTestObject(t, store, 0, dbstore.FlagWizard)
			wizard := addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagProgrammer|dbstore.FlagWizard)
			if ec := store.DirectTxn().DefineProperty(0, "log", dbstore.NewProperty(types.NewEmptyList(), wizard, dbstore.PropRead|dbstore.PropWrite, false, true)); ec != types.E_NONE {
				t.Fatal(ec)
			}
			addTestVerb(store, 0, "note", `#0.log = {@#0.log, args};`)
			addTestVerb(store, 0, "do_login_command", `if (argstr == "")`, test.connect, `return;`, `endif`,
				`#0:note("login", argstr);`, `return argstr == "#2" ? #2 | 0;`)
			addTestVerb(store, 0, "do_command", `#0:note("command", argstr);`, `return 1;`)
			addTestVerb(store, 0, "do_out_of_band_command", `#0:note("oob", argstr);`)
			addTestVerb(store, 0, "user_connected", `#0:note("connected");`)
			addTestVerb(store, 0, "user_disconnected", `#0:note("closed", args[1] == #2 ? 1 | 0);`)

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
			processor.Start()
			processor.HandleConnection(cm.NewConnectionFromTransport(newRecordingTransport("client")))

			var got string
			for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
				log, _ := store.DirectTxn().PropertyValue(0, "log")
				if got = log.String(); got == test.want {
					return
				}
			}
			t.Errorf("log is\n%s, want\n%s", got, test.want)
		})
	}
}
