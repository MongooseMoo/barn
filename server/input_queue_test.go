package server

import (
	"fmt"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/types"
)

// Each case is a few tasks, each run after the queue has settled, and the log
// that commands, out-of-band lines and reads leave behind. ToastStunt gives the
// same logs (conformance server/connection_input_queue.yaml).
func TestInputQueueFollowsOptionsWhenALineLeavesIt(t *testing.T) {
	for _, test := range []struct {
		name string
		runs []string
		want string
	}{
		{
			name: "lines queued before hold-input stay",
			runs: []string{
				`force_input(p, "one"); force_input(p, "two"); force_input(p, "three", 1); set_connection_option(p, "hold-input", 1);`,
				`#0:note("now", read(p, 1));`,
				`set_connection_option(p, "hold-input", 0);`,
			},
			want: `{{"now", "three"}, {"command", "one"}, {"command", "two"}}`,
		},
		{
			name: "read takes the first line, not the first held one",
			runs: []string{
				`force_input(p, "one"); read(p, 1); force_input(p, "two"); set_connection_option(p, "hold-input", 1); force_input(p, "three"); #0:note("now", read(p, 1));`,
			},
			want: `{{"now", "two"}}`,
		},
		{
			name: "out-of-band lines run when disable-oob goes off",
			runs: []string{
				`set_connection_option(p, "hold-input", 1); set_connection_option(p, "disable-oob", 1); force_input(p, "#$#one"); force_input(p, "two"); force_input(p, "#$#three");`,
				`set_connection_option(p, "disable-oob", 0);`,
			},
			want: `{{"oob", "#$#one"}, {"oob", "#$#three"}}`,
		},
		{
			name: "released lines run before a task goes on after suspend(0)",
			runs: []string{
				`set_connection_option(p, "hold-input", 1); force_input(p, "one"); force_input(p, "two"); suspend(0); set_connection_option(p, "hold-input", 0); suspend(0); #0:note("on"); set_connection_option(p, "hold-input", 1); set_connection_option(p, "disable-oob", 1); force_input(p, "#$#three"); suspend(0); set_connection_option(p, "disable-oob", 0); suspend(0); #0:note("on");`,
			},
			want: `{{"command", "one"}, {"command", "two"}, {"on"}, {"oob", "#$#three"}, {"on"}}`,
		},
		{
			name: "out-of-band lines are ordinary once disable-oob is on",
			runs: []string{`force_input(p, "#$#one"); force_input(p, "#$\"two"); set_connection_option(p, "disable-oob", 1);`},
			want: `{{"command", "#$#one"}, {"command", "#$\"two"}}`,
		},
		{
			name: "no line runs in the middle of a task",
			runs: []string{
				`force_input(p, "one"); #0:note("now", read(p, 1)); force_input(p, "two"); force_input(p, "three"); for i in [1..20000] endfor force_input(p, "four", 1); #0:note("now", read(p, 1));`,
			},
			want: `{{"now", "one"}, {"now", "four"}, {"command", "two"}, {"command", "three"}}`,
		},
		{
			name: "a waiting reader takes a line past hold-input",
			runs: []string{
				`set_connection_option(p, "hold-input", 1); force_input(p, "one"); force_input(p, "two");`,
				`#0:note("read", read(p));`,
			},
			want: `{{"read", "one"}}`,
		},
		{
			name: "held lines outlive the connection",
			runs: []string{
				`set_connection_option(p, "hold-input", 1); set_connection_option(p, "disable-oob", 1); force_input(p, "#$\"one"); force_input(p, "#$#two");`,
				`boot_player(p);`,
				"#0:note(\"now\", read(p, 1)); #0:note(\"read\", read(p)); #0:note(\"now\", `read(p, 1) ! ANY');",
			},
			want: `{{"now", "#$\"one"}, {"read", "#$#two"}, {"now", E_INVARG}}`,
		},
		{
			name: "a reader on a lost connection gets E_INVARG after the last line",
			runs: []string{
				`set_connection_option(p, "hold-input", 1); force_input(p, "one");`,
				`boot_player(p);`,
				`fork (0) #0:note("read", read(p)); endfork flush_input(p);`,
				"fork (0) #0:note(\"read\", `read(p) ! ANY'); endfork",
			},
			want: `{{"read", E_INVARG}}`,
		},
		{
			name: "lines typed ahead of a boot run after it",
			runs: []string{`force_input(p, "one"); force_input(p, "#$#two"); boot_player(p);`},
			want: `{{"command", "one"}, {"oob", "#$#two"}}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := dbstore.NewStore()
			addTestObject(t, store, 0, dbstore.FlagWizard)
			player := addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagProgrammer|dbstore.FlagWizard)
			wizard := addTestObject(t, store, 3, dbstore.FlagUser|dbstore.FlagProgrammer|dbstore.FlagWizard)
			if ec := store.DirectTxn().DefineProperty(0, "log", dbstore.NewProperty(types.NewEmptyList(), wizard, dbstore.PropRead|dbstore.PropWrite, false, true)); ec != types.E_NONE {
				t.Fatal(ec)
			}
			addTestVerb(store, 0, "note", `#0.log = {@#0.log, args};`)
			addTestVerb(store, 0, "do_command", `#0.log = {@#0.log, {"command", argstr}};`, `return 1;`)
			addTestVerb(store, 0, "do_out_of_band_command", `#0.log = {@#0.log, {"oob", argstr}};`)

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
			conn := cm.NewConnectionFromTransport(newRecordingTransport("client"))
			conn.noInitialInput = true
			if err := cm.SwitchPlayer(types.ObjID(-conn.ID), player); err != nil {
				t.Fatal(err)
			}
			processor.Start()
			go processor.HandleConnection(conn)

			settled := func() bool {
				processor.workersMu.Lock()
				defer processor.workersMu.Unlock()
				if len(processor.inputQueue) != 0 {
					return false
				}
				for id, lane := range processor.workers {
					lane.mu.Lock()
					idle := !lane.processing && !lane.closing && !lane.isFrozen() && processor.nextInput(lane, id).index < 0
					lane.mu.Unlock()
					if !idle {
						return false
					}
				}
				queued, suspended := rt.TaskSnapshots()
				return len(queued)+len(suspended) == 0
			}
			for _, code := range test.runs {
				ran := make(chan struct{})
				rt.StartEval(wizard, []string{`p = #2;`, code}, func(out engine.EvalOutcome) {
					defer close(ran)
					if text := out.CommandOutput(); text != "{1, 0}" {
						t.Errorf("%s: %s", code, text)
					}
				}, nil)
				select {
				case <-ran:
				case <-time.After(10 * time.Second):
					t.Fatalf("%s never ended", code)
				}
				// Idle three times in a row: a finished slice wakes its lanes and forks.
				for deadline, idle := time.Now().Add(10*time.Second), 0; idle < 3; time.Sleep(2 * time.Millisecond) {
					if idle++; !settled() {
						idle = 0
					}
					if time.Now().After(deadline) {
						t.Fatalf("input never settled after %s", code)
					}
				}
			}
			log, ec := store.DirectTxn().PropertyValue(0, "log")
			if ec != types.E_NONE {
				t.Fatal(ec)
			}
			if got := fmt.Sprint(log); got != test.want {
				t.Errorf("log = %s\nwant  %s", got, test.want)
			}
		})
	}
}
