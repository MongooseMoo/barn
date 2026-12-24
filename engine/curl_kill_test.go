package engine

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestDirectKillStopsInlineCurlContinuation(t *testing.T) {
	for _, command := range []string{`curl(%q, 0, 30)`, `call_function("curl", %q, 0, 30)`} {
		t.Run(strings.SplitN(command, "(", 2)[0], func(t *testing.T) {
			entered, cancelled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
				close(entered)
				select {
				case <-req.Context().Done():
					close(cancelled)
				case <-release:
				}
			}))
			defer server.Close()
			defer close(release)
			options, err := config.Parse(strings.NewReader("OUTBOUND_ALLOWLIST = "+server.Listener.Addr().String()), "inline curl cancellation")
			if err != nil {
				t.Fatal(err)
			}
			store := newConflictTestStore(t)
			var continued atomic.Bool
			suffix := builtins.BuiltinFunc(func(_ *builtins.Execution, _ []types.Value) types.Result {
				continued.Store(true)
				return types.Ok(types.NewInt(0))
			})
			rt := newTestRuntimeWithWorkersAndBuiltins(t, store, options, 2, testBuiltinSlot("observe_suffix", 0, 0, nil, &suffix))
			code := fmt.Sprintf(`set_thread_mode(0); #0.v = 5; try %s; finally observe_suffix(); #0.v = 99; endtry return 0;`, fmt.Sprintf(command, server.URL))
			ticks, seconds := foregroundTaskLimits(store)
			victim := NewTaskFull(8801, 0, compileTestProgram(t, rt.registry, code), ticks, seconds)
			makeTestWizard(victim.Context, store)
			rt.taskManager.RegisterTask(victim)
			done := make(chan error, 1)
			go func() { done <- rt.runTask(victim) }()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("loopback request did not start")
			}
			if got := readRootV(t, store); got != 5 {
				t.Fatalf("pre-request publication = %d, want 5", got)
			}
			if err := rt.KillTask(victim.ID, 0); err != nil {
				t.Fatal(err)
			}
			select {
			case <-cancelled:
			case <-time.After(5 * time.Second):
				t.Fatal("the server did not observe request cancellation")
			}
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("killed task did not settle")
			}
			if got := readRootV(t, store); got != 5 || continued.Load() || victim.GetState() != task.TaskKilled {
				t.Fatalf("stored value=%d suffix ran=%t task=%v; want 5, false, killed", got, continued.Load(), victim.GetState())
			}
		})
	}
}

// A MOO kill_task() interrupts a pending inline curl() (issue #1352). The
// split I/O boundary (engine/split_io.go BeginExternalIO) commits the slice
// prefix and releases the commit gate before the request, so the killer's
// task-row publication needs no grant the request holds. The published kill
// cancels the request and the victim's continuation never runs.
func TestMooKillInterruptsInlineCurl(t *testing.T) {
	for _, command := range []string{`curl(%q, 0, 30)`, `call_function("curl", %q, 0, 30)`} {
		t.Run(strings.SplitN(command, "(", 2)[0], func(t *testing.T) {
			entered, cancelled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
				close(entered)
				select {
				case <-req.Context().Done():
					close(cancelled)
				case <-release:
				}
			}))
			defer server.Close()
			defer close(release)
			options, err := config.Parse(strings.NewReader("OUTBOUND_ALLOWLIST = "+server.Listener.Addr().String()), "inline curl kill_task")
			if err != nil {
				t.Fatal(err)
			}
			store := newConflictTestStore(t)
			rt := newTestRuntimeWithWorkersAndBuiltins(t, store, options, 2)
			code := fmt.Sprintf(`set_thread_mode(0); #0.v = 5; try %s; finally #0.v = 99; endtry return 0;`, fmt.Sprintf(command, server.URL))
			ticks, seconds := foregroundTaskLimits(store)
			victim := NewTaskFull(8811, 0, compileTestProgram(t, rt.registry, code), ticks, seconds)
			makeTestWizard(victim.Context, store)
			rt.taskManager.RegisterTask(victim)
			victimDone := make(chan error, 1)
			go func() { victimDone <- rt.runTask(victim) }()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("loopback request did not start")
			}
			killer := newRowTask(t, rt, 8812, 0, "return kill_task(8811);")
			killerDone := make(chan error, 1)
			go func() { killerDone <- rt.runTask(killer) }()
			// Every wait below ends before the handler's release, so each step
			// happens while the request is still pending.
			for _, step := range []struct {
				name string
				done <-chan error
			}{{"kill_task()", killerDone}, {"victim", victimDone}} {
				select {
				case err := <-step.done:
					if err != nil {
						t.Fatalf("%s: %v", step.name, err)
					}
				case <-time.After(5 * time.Second):
					t.Fatalf("%s did not finish while the inline request was pending", step.name)
				}
			}
			select {
			case <-cancelled:
			case <-time.After(5 * time.Second):
				t.Fatal("the server did not observe request cancellation")
			}
			if got := resultString(killer); got != "0" {
				t.Fatalf("kill_task() = %s, want 0", got)
			}
			if got := readRootV(t, store); got != 5 || victim.GetState() != task.TaskKilled {
				t.Fatalf("stored value=%d victim=%v; want the committed prefix 5 and killed", got, victim.GetState())
			}
		})
	}
}
