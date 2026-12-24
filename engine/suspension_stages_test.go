package engine

import (
	"fmt"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	dbformat "github.com/MongooseMoo/barn/db/format"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// Exercise each point in a fresh world. Process-bound waits are interrupted
// only if the checkpoint precedes delivery. A completed slice must not replay.
func TestSuspensionCheckpointStages(t *testing.T) {
	for _, tc := range []struct {
		name, call string
		value      types.Value
	}{
		{"timer", "suspend(3600)", types.NewInt(0)},
		{"resume", "suspend()", types.NewStr("explicit")},
		{"resume-error", "suspend()", types.NewErr(types.E_NACC)},
		{"stdin", "read_stdin()", types.NewStr("lineX")},
		{"stdin-error", "read_stdin()", types.NewErr(types.E_NACC)},
		{"read", "read(#3)", types.NewStr("input")},
		{"read-error", "read(#3)", types.NewErr(types.E_INVARG)},
		{"http", `read_http("request", #3)["uri"]`, types.NewStr("/once")},
		{"exec", "exec()", types.NewList([]types.Value{types.NewInt(0), types.NewStr("out"), types.NewStr("")})},
	} {
		for _, stage := range []string{"waiting", "delivered", "finished"} {
			t.Run(tc.name+"/"+stage, func(t *testing.T) {
				// Drive the normal exec task transitions without starting a child.
				var exec builtins.BuiltinFunc = func(ctx *builtins.Execution, _ []types.Value) types.Result {
					if !ctx.Task.SuspendExec("child", nil) {
						return types.Err(types.E_INVARG)
					}
					return types.Suspend(-1)
				}
				slot := testBuiltinSlot("exec", 0, 0, nil, &exec)
				store := checkpointTaskOrderStore(t)
				rt := newTestRuntimeWithWorkersAndBuiltins(t, store, config.DefaultOptions(), 1, slot)
				r, w := io.Pipe()
				defer r.Close()
				defer w.Close()
				configureTestHost(rt.session, func(h *builtins.Host) {
					h.ProcessStdin = builtins.NewProcessStdin(r)
					h.ConnManager = &evalCommandStubConnManager{player: 3, conn: &evalCommandStubConn{id: 7}}
				})
				if out := rt.Eval(3, []string{`add_property(#0, "effects", {}, {#3, "rw"}); return 1;`}); out.Result.Flow != types.FlowReturn {
					t.Fatal(out.Result)
				}
				code := fmt.Sprintf(`try outcome = {"returned", %s}; except e (ANY) outcome = {"raised", e[1]}; endtry #0.effects = {@#0.effects, {task_id(), outcome}}; return 1;`, tc.call)
				id := rt.CreateBackgroundTask(3, compileTestProgram(t, rt.registry, code), 0)
				target := rt.GetTask(id)
				rt.ProcessReadyTasks()
				if target.GetState() != task.TaskSuspended {
					t.Fatalf("task %d: expected waiting, got %v (%+v)", id, target.GetState(), target.Result)
				}
				reader := tc.name == "read" || tc.name == "read-error"
				if (rt.taskManager.FindReadingTask(3) == target) != reader ||
					rt.session.HasPendingHTTPRead(3) != (tc.name == "http") {
					t.Fatalf("unexpected waiter registration for task %d", id)
				}
				now := time.Now()
				deadline := target.ReadyDeadline(now)
				if tc.name == "timer" {
					if !deadline.After(now) || target.ResumeDue(deadline.Add(-time.Nanosecond)) {
						t.Fatalf("timer must wait until %v, state=%v", deadline, target.GetState())
					}
					now = deadline.Add(time.Second)
				} else if !deadline.IsZero() {
					t.Fatalf("task %d waiting for input or explicit delivery has deadline %v", id, deadline)
				}
				drive := func(world *Runtime) int {
					at := now
					if tc.name != "timer" {
						at = time.Now().Add(time.Second) // checkpoint times have second precision
					}
					return world.runReadyTasks(world.scheduler.Ready(at, world.taskManager.Awake(at)))
				}
				deliver := func() {
					t.Helper()
					switch tc.name {
					case "timer":
						if !target.ResumeDue(now) {
							t.Fatal("timer not due")
						}
					case "read", "read-error":
						// Connection input claims the VM synchronously. Stop at the
						// actual handoff instead of inventing a queued reader.
						if stage == "delivered" {
							if !target.ResumeReadingAndClaim(3, tc.value) || target.GetState() != task.TaskRunning ||
								rt.taskManager.FindReadingTask(3) != nil || !target.PendingWakeValue().Equal(tc.value) {
								t.Fatalf("input claim: state=%v wake=%v", target.GetState(), target.PendingWakeValue())
							}
						} else if !rt.resumeReadingTask(3, tc.value) || target.GetState() != task.TaskCompleted {
							t.Fatalf("input delivery: state=%v", target.GetState())
						}
						return
					case "http":
						if handled, _ := rt.session.HandleHeldInput(3, 7, "GET /once HTTP/1.1~0D~0A~0D~0A", false); !handled {
							t.Fatal("request refused")
						}
					case "exec":
						if !target.CompleteExec(tc.value) {
							t.Fatal("child completion refused")
						}
					case "stdin", "stdin-error":
						line := "line\n"
						if tc.name == "stdin-error" {
							line = "a-prefixed input\n"
						}
						if _, err := io.WriteString(w, line); err != nil {
							t.Fatal(err)
						}
						for until := time.Now().Add(5 * time.Second); target.GetState() == task.TaskSuspended; {
							if time.Now().After(until) {
								t.Fatal("input delivery timed out")
							}
							time.Sleep(time.Millisecond)
						}
					default:
						if !target.Resume(tc.value) {
							t.Fatal("resume refused")
						}
					}
					if target.GetState() != task.TaskQueued || rt.taskManager.FindReadingTask(3) != nil || rt.session.HasPendingHTTPRead(3) {
						t.Fatalf("expected queued with no waiter, got %v", target.GetState())
					}
				}
				if stage != "waiting" {
					deliver()
				}
				if stage == "finished" && ((!reader && drive(rt) != 1) || target.GetState() != task.TaskCompleted) {
					t.Fatalf("expected completed, got %v", target.GetState())
				}
				q, s := rt.TaskSnapshots()
				if len(q) != 0 || (stage == "finished" && len(s) != 0) ||
					(stage != "finished" && (len(s) != 1 || s[0].ID != id)) {
					t.Fatalf("task %d: got %d queued and %d saved", id, len(q), len(s))
				}
				path := filepath.Join(t.TempDir(), "stage.db")
				if err := dbformat.WriteCheckpoint(path, store, q, s, nil); err != nil {
					t.Fatal(err)
				}
				db, err := dbformat.LoadDatabaseReadOnly(path + ".new")
				if err != nil {
					t.Fatal(err)
				}
				loaded, err := db.NewStoreFromDatabase()
				if err != nil {
					t.Fatal(err)
				}
				next := newTestRuntimeWithWorkersAndBuiltins(t, loaded, config.DefaultOptions(), 1, slot)
				if err := next.LoadSuspendedTasks(db.SuspendedTasks); err != nil {
					t.Fatal(err)
				}
				interrupted := stage == "waiting" && tc.call != "suspend()" && tc.name != "timer"
				if stage == "waiting" {
					deliver()
				}
				if reader && stage == "delivered" {
					scope, err := rt.admission.Enter(rt.inputAdmissionContext, inputAdmissionKey(3))
					if err != nil {
						t.Fatal(err)
					}
					_, err = rt.runTaskAdmitted(target, scope, true)
					scope.Finish()
					if err != nil {
						t.Fatal(err)
					}
					rt.settleTaskResult(target, nil)
				}
				if next.taskManager.FindReadingTask(3) != nil || next.session.HasPendingHTTPRead(3) {
					t.Fatal("stale input waiter after restart")
				}
				if stage != "finished" {
					saved := next.GetTask(id)
					if saved == nil {
						t.Fatalf("lost task %d", id)
					}
					pending := saved.PendingWakeValue()
					if interrupted || stage == "delivered" {
						at := time.Now()
						if due := saved.ReadyDeadline(at); due.IsZero() || due.After(at.Add(time.Second)) {
							t.Fatalf("task %d: expected runnable, got state=%v pending=%v deadline=%v", id, saved.GetState(), pending, due)
						}
					}
					switch {
					case interrupted:
						if !s[0].IsInterruptedForPersistence() || pending != types.NewErr(types.E_INTRPT) {
							t.Fatalf("task %d: expected interrupted snapshot and E_INTRPT, got interrupted=%t pending=%v", id, s[0].IsInterruptedForPersistence(), pending)
						}
					case stage == "delivered":
						if s[0].IsInterruptedForPersistence() || !pending.Equal(s[0].WakeValue) || pending.IsNone() {
							t.Fatalf("task %d: pending value %v, want %v without interruption", id, pending, s[0].WakeValue)
						}
					case tc.name == "timer":
						if diff := saved.ReadyDeadline(now).Sub(deadline); diff < -time.Second || diff > time.Second {
							t.Fatalf("timer deadline changed by %v", diff)
						}
					default:
						if !saved.ReadyDeadline(now).IsZero() || drive(next) != 0 || !saved.Resume(tc.value) {
							t.Fatal("indefinite suspension did not await explicit resume")
						}
					}
				}
				for _, world := range []*Runtime{rt, next} {
					ran := drive(world)
					wantDispatch := 1
					if stage == "finished" || (reader && world == rt) {
						wantDispatch = 0
					}
					if ran != wantDispatch || drive(world) != 0 {
						t.Fatalf("reloaded=%t task %d: unexpected dispatch count %d", world == next, id, ran)
					}
					branch, result := "returned", tc.value
					if tc.name == "resume-error" || tc.name == "read-error" {
						branch = "raised"
					}
					if world == next && interrupted {
						branch, result = "raised", types.NewErr(types.E_INTRPT)
					}
					got := world.Eval(3, []string{"return #0.effects;"}).Result.Val
					want := fmt.Sprintf(`{{%d, {"%s", %s}}}`, id, branch, result.String())
					if got.String() != want {
						t.Fatalf("reloaded=%t: got %s, want %s", world == next, got, want)
					}
				}
			})
		}
	}
}
