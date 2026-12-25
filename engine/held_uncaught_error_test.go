package engine

import (
	"strings"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// Toast holds an error nothing catches outside the task while finally bodies
// run (execute.cc save_handler_info) and reports it if that run ends in an
// abort, whatever aborted it. Each run starts with none held
// (run_interpreter), so a suspend loses it.
func TestHeldUncaughtErrorIsReportedWhenTheRunAborts(t *testing.T) {
	const uncaught = "#0.log = {@#0.log, {\"uncaught\", args[1], args[2], length(args[4])}};\nreturn 1;"
	const timeout = "#0.log = {@#0.log, {\"timeout\", args[1]}};\nreturn 1;"
	const kill = "\nkill_task(task_id());\n"
	verbs := map[string]string{
		"handle_uncaught_error": uncaught,
		"handle_task_timeout":   timeout,
		"raises":                "raise(E_PERM, \"deep\");",
		"discards":              "try\nraise(E_PERM, \"gone\");\nfinally\nreturn 1;\nendtry",
	}
	for _, test := range []struct{ name, program, want string }{
		{"finally kills", "try\nraise(E_PERM, \"first\");\nfinally" + kill + "endtry", `{{"uncaught", E_PERM, "first", 1}}`},
		{"finally kills after unwinding a call", "try\n#0:raises();\nfinally" + kill + "endtry", `{{"uncaught", E_PERM, "deep", 2}}`},
		{"outer finally kills", "try\ntry\nraise(E_PERM, \"first\");\nfinally\nx = 1;\nendtry\nfinally" + kill + "endtry", `{{"uncaught", E_PERM, "first", 1}}`},
		{"finally ends", "try\nraise(E_PERM, \"first\");\nfinally\nx = 1;\nendtry", `{{"uncaught", E_PERM, "first", 1}}`},
		{"finally forks then kills", "try\nraise(E_PERM, \"first\");\nfinally\nfork (1000)\nendfork" + kill + "endtry", `{{"uncaught", E_PERM, "first", 1}}`},
		{"finally suspends then kills", "try\nraise(E_PERM, \"first\");\nfinally\nsuspend(0);" + kill + "endtry", `{}`},
		{"finally suspends", "try\nraise(E_PERM, \"first\");\nfinally\nsuspend(0);\nendtry", `{}`},
		{"finally raises", "try\nraise(E_PERM, \"first\");\nfinally\nraise(E_ARGS, \"second\");\nendtry", `{{"uncaught", E_ARGS, "second", 1}}`},
		{"finally suspends then raises", "try\nraise(E_PERM, \"first\");\nfinally\nsuspend(0);\nraise(E_ARGS, \"second\");\nendtry", `{{"uncaught", E_ARGS, "second", 1}}`},
		{"finally discards the error and the task is killed", "#0:discards();" + kill, `{{"uncaught", E_PERM, "gone", 2}}`},
		{"finally discards the error and the task is killed after a suspend", "#0:discards();\nsuspend(0);" + kill, `{}`},
		{"finally discards the error and the task returns", "#0:discards();", `{}`},
		{"finally raises and discards another error", "try\nraise(E_PERM, \"first\");\nfinally\n#0:discards();\nendtry", `{{"uncaught", E_PERM, "gone", 2}}`},
		{"caught error", "try\ntry\nraise(E_PERM, \"first\");\nfinally" + kill + "endtry\nexcept (E_PERM)\nendtry", `{}`},
		{"plain kill", kill[1:], `{}`},
		{"finally runs out of ticks", "try\nraise(E_PERM, \"first\");\nfinally\nwhile (1)\nendwhile\nendtry", `{{"timeout", "ticks"}}`},
		{"finally suspends then runs out of ticks", "try\nraise(E_PERM, \"first\");\nfinally\nsuspend(0);\nwhile (1)\nendwhile\nendtry", `{{"timeout", "ticks"}}`},
		{"out of ticks runs no finally", "try\nwhile (1)\nendwhile\nfinally" + kill + "endtry", `{{"timeout", "ticks"}}`},
		{"forked task", "fork (0)\ntry\nraise(E_PERM, \"first\");\nfinally" + kill + "endtry\nendfork", `{{"uncaught", E_PERM, "first", 1}}`},
		{"forked task runs out of ticks", "fork (0)\ntry\nraise(E_PERM, \"first\");\nfinally\nwhile (1)\nendwhile\nendtry\nendfork", `{{"timeout", "ticks"}}`},
		{"recycle hook", "try\nrecycle(#5);\nexcept (E_NONE)\n#0.log = \"caught\";\nendtry", `{{"uncaught", E_PERM, "hook", 3}}`},
		{"recycle hook suspends", "try\nrecycle(#6);\nexcept (E_NONE)\n#0.log = \"caught\";\nendtry", `{}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := newToastExportStore(t, verbs)
			for id, cleanup := range map[types.ObjID]string{5: "x = 1;", 6: "suspend(0);"} {
				addServerVerbTestObject(t, store, id, 0)
				store.AddVerb(id, dbstore.NewVerb([]string{"recycle"}, 2, dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
					dbstore.VerbArgs{This: "this", Prep: "none", That: "this"}, []string{"try", "raise(E_PERM, \"hook\");", "finally", cleanup, "endtry"}))
			}
			rt := newTestRuntimeWithBuiltins(t, store)
			defer rt.Stop()
			ticks, seconds := backgroundTaskLimits(rt.store)
			started := NewTaskFull(7201, 2, compileTestProgram(t, rt.registry, test.program), ticks, seconds)
			rt.populateContextDependencies(started.Context)
			started.IsForked = true
			started.ForkCreator = rt
			rt.QueueTask(started)
			for range 5 {
				rt.ProcessReadyTasks()
			}
			if state := started.GetState(); state != task.TaskKilled && state != task.TaskCompleted {
				t.Fatalf("task ended in state %v", state)
			}
			if got, code := store.DirectTxn().PropertyValue(0, "log"); code != types.E_NONE || got.String() != test.want {
				t.Fatalf("#0.log = %s (%s), want %s", got, code, test.want)
			}
		})
	}
}

// A finally body lets a caught error continue even in a verb without the d
// flag, which only turns the errors of its own instructions into values.
func TestFinallyInNonDebugVerbLetsErrorContinue(t *testing.T) {
	store := newToastExportStore(t, map[string]string{
		"raises": "raise(E_PERM, \"deep\");",
	})
	addNonDebugVerb(store, "quiet", "try\n#0:raises();\nfinally\n#0.n = #0.n + 1;\nendtry\n#0.n = #0.n + 10;\nreturn 5;")
	rt := newTestRuntimeWithBuiltins(t, store)
	defer rt.Stop()
	if got := rt.EvalCommandOutput(2, "try return #0:quiet(); except e (E_PERM) return {e[2], #0.n}; endtry"); got != `{1, {"deep", 1}}` {
		t.Fatalf("got %s, want the except arm to see the error", got)
	}
}

func addNonDebugVerb(store *dbstore.Store, name, source string) {
	store.AddVerb(0, dbstore.NewVerb([]string{name}, 2, dbstore.VerbRead|dbstore.VerbExecute,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "this"}, strings.Split(source, "\n")))
}
