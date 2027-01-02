package engine

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/command"
	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/internal/flightrecorder"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestCommandWorkerClockLimitAndRelease(t *testing.T) {
	store := dbstore.NewStore()
	addServerVerbTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
	store.AddVerb(2, dbstore.NewVerb([]string{"do_command"}, 2,
		dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
		dbstore.VerbArgs{This: "none", Prep: "none", That: "none"},
		[]string{"return 42;"}))
	rt := newRuntimeWithWorkerCount(store, config.Options{}, 1)
	defer rt.Stop()
	first, second := rt.NewCommandWorker(), rt.NewCommandWorker()
	defer first.Close()
	defer second.Close()
	run := func(worker *CommandWorker, wantBorrowed bool) {
		t.Helper()
		result, err := worker.RunDoCommand(2, nil, 2, "look", nil)
		if err != nil || result.Val != types.NewInt(42) || worker.borrowed != wantBorrowed {
			t.Fatalf("do_command = %+v, err %v, borrowed %v, want %v", result, err, worker.borrowed, wantBorrowed)
		}
	}
	run(first, true)
	run(first, true)
	run(second, false)
	first.Close()
	run(second, true)
	second.Close()
	if len(rt.scheduler.inputClocks) != 0 {
		t.Fatal("idle inputs retained their clocks")
	}
}

func TestExecuteVerbTaskSyncReturnsRecoveredTaskPanic(t *testing.T) {
	traceConfig := flightrecorder.DefaultConfig()
	traceConfig.Directory = t.TempDir()
	recorder, err := flightrecorder.Start(traceConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(recorder.Stop)

	store := dbstore.NewStore()
	addServerVerbTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
	store.AddVerb(2, dbstore.NewVerb([]string{"panic-command"}, 2,
		dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
		dbstore.VerbArgs{This: "none", Prep: "none", That: "none"},
		[]string{"panic_for_command_test();"}))

	var panicForCommandTestBuiltin builtins.BuiltinFunc
	runtime := newTestRuntimeWithBuiltins(t, store, testBuiltinSlot("panic_for_command_test", 0, 0, []int64{}, &panicForCommandTestBuiltin))
	panicForCommandTestBuiltin = func(_ *builtins.Execution, _ []types.Value) types.Result {
		panic("command task exploded")
	}

	cmd := command.ParseCommand("panic-command")
	match := command.FindVerb(store, 2, 2, cmd)
	if match == nil {
		t.Fatal("command verb was not found")
	}

	err = runtime.ExecuteVerbTaskSync(2, match, cmd, "")
	if err == nil || !strings.Contains(err.Error(), "internal panic: command task exploded") {
		t.Fatalf("ExecuteVerbTaskSync error = %v, want recovered panic", err)
	}
	recorder.Stop()
	files, err := os.ReadDir(traceConfig.Directory)
	if err != nil || len(files) != 1 || !strings.HasSuffix(files[0].Name(), "-panic.trace") {
		t.Fatalf("recovered task panic files = %v, %v", files, err)
	}
}

func TestRecoveredTaskDiscardsOnlySpeculativeForksAndEffects(t *testing.T) {
	for _, test := range []struct {
		name         string
		program      string
		wantChildren int
	}{
		{"before first commit", `fork child (60) return 1; endfork stage_test_effect(child); recover_test_sentinel();`, 1},
		{"after renewal", `fork kept (60) return 1; endfork stage_test_effect(kept);
			test_renewal_boundary();
			fork child (60) return 2; endfork stage_test_effect(child); recover_test_sentinel();`, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := newBoundaryTestStore(t)
			var children, started []int64
			var stage builtins.BuiltinFunc = func(ctx *builtins.Execution, args []types.Value) types.Result {
				id := args[0].Int()
				children = append(children, id)
				ctx.PendingEffects = append(ctx.PendingEffects, task.PendingEffect{
					Kind:  task.PendingEffectAsyncStart,
					Start: func() { started = append(started, id) },
				})
				return types.Ok(types.NewInt(0))
			}
			var boundary builtins.BuiltinFunc = func(*builtins.Execution, []types.Value) types.Result {
				return types.Ok(types.NewInt(0))
			}
			renewal := testBuiltinSlot("test_renewal_boundary", 0, 0, nil, &boundary)
			renewal.Effect, renewal.Boundary = builtins.Irreversible, builtins.HoldGate
			sentinel := errors.New("recover test sentinel")
			var abort builtins.BuiltinFunc = func(*builtins.Execution, []types.Value) types.Result {
				panic(sentinel)
			}
			runtime := newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{}, 1, renewal,
				testBuiltinSlot("stage_test_effect", 1, 1, []int64{int64(types.TYPE_INT)}, &stage),
				testBuiltinSlot("recover_test_sentinel", 0, 0, nil, &abort))
			parent := registerRowTask(t, runtime, 7101, 0, test.program)
			err := runtime.runTask(parent)
			if err == nil || !strings.Contains(err.Error(), sentinel.Error()) || parent.GetState() != task.TaskKilled {
				t.Fatalf("task result = %v, state = %v, want recovered sentinel and killed state", err, parent.GetState())
			}
			if len(children) != test.wantChildren {
				t.Fatalf("observed %d forks, want %d", len(children), test.wantChildren)
			}
			unpublished := children[len(children)-1]
			if runtime.GetTask(unpublished) != nil {
				t.Errorf("unpublished child %d survived recovery", unpublished)
			}
			if _, ok := store.TaskRow(unpublished); ok {
				t.Errorf("unpublished child %d has a committed task row", unpublished)
			}
			if len(parent.CreatedForks) != 0 || len(parent.ContextValue().PendingEffects) != 0 {
				t.Errorf("killed task still holds %d forks and %d effects", len(parent.CreatedForks), len(parent.ContextValue().PendingEffects))
			}
			committed := children[:len(children)-1]
			if !slices.Equal(started, committed) {
				t.Errorf("activated effects = %v, want only committed %v", started, committed)
			}
			for _, child := range committed {
				if _, ok := store.TaskRow(child); !ok || runtime.GetTask(child) == nil {
					t.Errorf("child %d published by renewal was lost", child)
				}
			}
		})
	}
}

func TestForkCleanupKeepsPublishedTaskRow(t *testing.T) {
	store := newBoundaryTestStore(t)
	runtime := newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{}, 1)
	child := registerRowTask(t, runtime, 7103, 0, "return 1;")
	parent := newRowTask(t, runtime, 7102, 0, "return 1;")
	// Model the gap between row publication and clearing the parent list.
	parent.CreatedForks = []int64{child.ID}
	runtime.discardCreatedForks(parent)
	if runtime.GetTask(child.ID) != child || child.GetState() != task.TaskQueued {
		t.Fatalf("published child did not stay queued")
	}
	if _, ok := store.TaskRow(child.ID); !ok {
		t.Fatal("published child lost its task row")
	}
}
