package engine

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/compiler"
	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestSliceAttemptReturnsSnapshot(t *testing.T) {
	for _, outcome := range []string{"killed-before", "killed-staged", "killed-commit", "playback", "launch-error", "retry"} {
		t.Run(outcome, func(t *testing.T) {
			store := newBoundaryTestStore(t)
			const id = 78003
			killed := dbstore.TaskRow{Status: dbstore.TaskRowKilled}
			calls := 0
			var previous *task.Context
			var probe builtins.BuiltinFunc = func(ctx *builtins.Execution, _ []types.Value) types.Result {
				calls++
				if store.ActiveReadTransactions() != 1 || previous != nil && previous != ctx.Context && previous.StoreTxn != store.DirectTxn() {
					t.Fatal("failed attempt still attached on retry")
				}
				previous = ctx.Context
				switch outcome {
				case "killed-staged":
					ctx.StoreTxn.StageTaskRow(id, killed)
				case "killed-commit":
					store.PutTaskRow(id, killed)
				case "retry":
					ctx.ConflictRetryRequested = calls == 1
				}
				return types.Ok(types.NewInt(42))
			}
			s := newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{}, 1,
				testBuiltinSlot("probe_snapshot", 0, 0, []int64{}, &probe))
			defer s.Stop()
			tk := elleTask(t, s, id, "return probe_snapshot();")
			store.PutTaskRow(id, dbstore.TaskRow{Status: dbstore.TaskRowRunning})
			wantCalls := 1
			switch outcome {
			case "killed-before":
				store.PutTaskRow(id, killed)
				wantCalls = 0
			case "playback":
				tk.playback = &replayPlayback{}
			case "launch-error":
				tk.Program = nil
				wantCalls = 0
			case "retry":
				wantCalls = 2
			}
			err := s.runTask(tk)
			if outcome == "launch-error" {
				if err == nil || !strings.Contains(err.Error(), "no compiled program") {
					t.Fatalf("launch error: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if calls != wantCalls || strings.HasPrefix(outcome, "killed") && tk.GetState() != task.TaskKilled {
				t.Fatalf("probe calls=%d state=%v", calls, tk.GetState())
			}
			if tk.playback != nil && (tk.playback.err != nil || tk.playback.result.Val.Int() != 42) {
				t.Fatalf("playback: %+v", tk.playback)
			}
			if outcome == "retry" && tk.Result.Val.Int() != 42 {
				t.Fatalf("retry result: %+v", tk.Result)
			}
			if n := store.ActiveReadTransactions(); n != 0 || tk.ContextValue().StoreTxn != store.DirectTxn() {
				t.Fatalf("retained transaction after %s: %d readers", outcome, n)
			}
		})
	}
}

func TestReadPredictionForkAndResume(t *testing.T) {
	store := newBoundaryTestStore(t)
	rt := NewRuntime(store)
	defer rt.Stop()
	out := rt.Eval(0, []string{
		"fork child (0) n = suspend(); #0.write_value = n; return n; endfork",
		"return child;",
	})
	if out.Panic != nil || out.Result.Flow != types.FlowReturn {
		t.Fatalf("create fork: %+v", out)
	}
	child := rt.GetTask(out.Result.Val.Int())
	if child == nil || child.VM() != nil {
		t.Fatal("expected a queued fork without a VM")
	}
	// Warm the prediction for the frame the first attempt will install.
	build := rt.forkFirstRunRebuilder(child, child.TicksLimit)
	if build == nil {
		t.Fatal("missing fork constructor")
	}
	child.SetVM(build())
	if child.VM().CurrentFrame() == nil {
		t.Fatal("missing installed fork frame")
	}
	child.VerbName = "read_mostly"
	warm := func() {
		t.Helper()
		for range readStreak {
			rt.readHints.predict(child).record(true)
		}
		if !rt.readHints.predict(child).hint {
			t.Fatal("saved frame never became eligible")
		}
	}
	warm()
	if rt.ProcessReadyTasks() != 1 || child.GetState() != task.TaskSuspended {
		t.Fatalf("lost suspension after prediction: %v", child.GetState())
	}
	if err := rt.ResumeTask(child.ID, types.NewInt(9)); err != nil {
		t.Fatal(err)
	}
	warm()
	if rt.ProcessReadyTasks() != 1 || child.GetState() != task.TaskCompleted {
		t.Fatalf("lost resumed write: %v", child.GetState())
	}
	if v, ec := store.DirectTxn().PropertyValue(0, "write_value"); ec != types.E_NONE || v.Int() != 9 || store.ActiveReadTransactions() != 0 {
		t.Fatalf("resumed write=%v error=%v readers=%d", v, ec, store.ActiveReadTransactions())
	}
}

func TestReadPredictionDoesNotSpendObjectNumber(t *testing.T) {
	store := newBoundaryTestStore(t)
	s := newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{}, 1)
	defer s.Stop()
	task := elleTask(t, s, 78002, `before = max_object();
		first = toobj(toint(before) + 1);
		o = create(#-1);
		recycle(o);
		reset_max_object();
		again = create(#-1);
		return o == first && again == first && valid(again);`)
	task.VerbName = "read_mostly"
	for range readStreak {
		s.readHints.predict(task).record(true)
	}
	if !s.readHints.predict(task).hint {
		t.Fatal("prediction did not warm")
	}
	if err := s.runTask(task); err != nil {
		t.Fatal(err)
	}
	if task.Result.Flow != types.FlowReturn || !task.Result.Val.Truthy() {
		t.Fatalf("speculation changed object numbers: %+v", task.Result)
	}
}

func TestReadPredictionRetriesBeforeEffect(t *testing.T) {
	store := newBoundaryTestStore(t)
	desc, calls := bumpReadValueLiveOnce(t, store)
	s := newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{}, 1, desc)
	defer s.Stop()
	var logs bytes.Buffer
	task := elleTask(t, s, 78001, `before=#0.read_value;
		bump_read_value_live_once();
		server_log("after-retry");
		return before;`)
	task.VerbName = "read_mostly"
	task.Context.Log = slog.New(slog.NewTextHandler(&logs, nil))
	for range readStreak {
		s.readHints.predict(task).record(true)
	}
	if !s.readHints.predict(task).hint {
		t.Fatal("prediction did not warm")
	}
	if err := s.runTask(task); err != nil {
		t.Fatal(err)
	}
	if task.Result.Flow != types.FlowReturn || task.Result.Val.Int() != 1 || *calls != 2 ||
		strings.Count(logs.String(), "after-retry") != 1 || store.CommitRetries() != 0 {
		t.Fatalf("result=%v calls=%d log=%q contention retries=%d", task.Result, *calls, logs.String(), store.CommitRetries())
	}
	assertCommitGateReleased(t, store)
}

func TestReadPrediction(t *testing.T) {
	c := compiler.NewWithBuiltinEffects(map[string]int{"foo": 0, "bar": 1}, nil, []bool{true, false})
	leaf := bytecode.ProgramNoDirectWrites | bytecode.ProgramLeafReadOnly
	for source, want := range map[string]bytecode.ProgramFlags{
		"return this.name;":        leaf,
		"return foo();":            leaf,
		"return bar();":            0,
		"return this:look();":      bytecode.ProgramNoDirectWrites,
		"this.x = 1;":              0,
		"fork (0) return; endfork": 0,
	} {
		p, diags := c.CompileMOO([]string{source})
		if len(diags) > 0 || p.Flags != want {
			t.Fatalf("effects for %s: %v %v", source, p, diags)
		}
		task := NewTaskFull(1, 0, p, 10000, 10)
		task.VerbName = "display"
		var hints readHints
		if pred := hints.predict(task); pred.hint != (want == leaf) {
			t.Fatal("initial hint")
		}
		hints.predict(task).record(false)
		for range readStreak {
			pred := hints.predict(task)
			if pred.hint {
				t.Fatal("early promotion")
			}
			pred.record(true)
		}
		pred := hints.predict(task)
		if !pred.hint {
			t.Fatal("streak ignored")
		}
		pred.record(false)
		if hints.predict(task).hint {
			t.Fatal("write failed to suppress prediction")
		}
	}
}
