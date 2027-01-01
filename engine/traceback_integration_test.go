package engine

import (
	"strings"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// A verb that raises an uncaught error must produce exactly one log record
// carrying the whole traceback. This drives the real scheduler — a compiled verb
// raising a real E_TYPE — rather than a fabricated call stack, so it covers the
// actual call site in runTask rather than the formatting in isolation.
func TestUncaughtExceptionInRealTaskLogsOneRecord(t *testing.T) {
	store := dbstore.NewStore()
	addServerVerbTestObject(t, store, 0, dbstore.FlagWizard)
	addServerVerbTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
	store.AddVerb(0, dbstore.NewVerb([]string{"boom"}, 2,
		dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "this"},
		[]string{`x = 1 + "a";`}))

	s := NewRuntime(store)
	t.Cleanup(s.Stop)

	records := captureRecords(t, func() {
		if _, err := s.RunServerVerbTask(0, "boom", nil, 2); err != nil {
			t.Fatalf("run verb task: %v", err)
		}
	})

	var found map[string]any
	for _, rec := range records {
		if rec["msg"] == "uncaught exception" {
			if found != nil {
				t.Fatal("the traceback was logged as more than one record")
			}
			found = rec
		}
	}
	if found == nil {
		t.Fatalf("no uncaught-exception record was logged; got %#v", records)
	}

	if found["error"] != "E_TYPE" {
		t.Errorf("error = %v, want E_TYPE", found["error"])
	}
	if found["verb"] != "boom" {
		t.Errorf("verb = %v, want boom", found["verb"])
	}

	// The frames must locate the failure: the raising verb, and the line of source
	// that raised. That is the "why" an operator is reading the log for.
	frames, ok := found["frames"].([]any)
	if !ok || len(frames) == 0 {
		t.Fatalf("record carries no structured frames: %#v", found["frames"])
	}
	top, ok := frames[0].(map[string]any)
	if !ok {
		t.Fatalf("frame is not an object: %#v", frames[0])
	}
	if top["verb"] != "boom" {
		t.Errorf("top frame verb = %v, want boom", top["verb"])
	}
	if top["source"] != `x = 1 + "a";` {
		t.Errorf("top frame source = %v, want the raising line", top["source"])
	}
	if top["line"] != float64(1) {
		t.Errorf("top frame line = %v, want 1", top["line"])
	}

	// And the rendered text must be present and complete, so a human reads the
	// same traceback the player would have seen.
	tb, _ := found["traceback"].(string)
	if !strings.Contains(tb, "(End of traceback)") || !strings.Contains(tb, "Type mismatch") {
		t.Errorf("traceback text is missing or truncated: %q", tb)
	}
	if found["level"] != "ERROR" || found["handled"] != false || found["forked"] != false {
		t.Errorf("level/handled/forked = %v/%v/%v, want ERROR/false/false", found["level"], found["handled"], found["forked"])
	}
}

// uncaughtRecords returns the "uncaught exception" records, keyed by task verb.
func uncaughtRecords(t *testing.T, records []map[string]any) map[string][]map[string]any {
	t.Helper()
	byVerb := map[string][]map[string]any{}
	for _, rec := range records {
		if rec["msg"] == "uncaught exception" {
			verb, _ := rec["verb"].(string)
			byVerb[verb] = append(byVerb[verb], rec)
		}
	}
	return byVerb
}

// A forked task's error that #0:handle_uncaught_error handles is still logged
// once, at WARN, marked forked and handled, with the raise() message.
func TestHandledForkedUncaughtExceptionLogsOneWarnRecord(t *testing.T) {
	store := dbstore.NewStore()
	addServerVerbTestObject(t, store, 0, dbstore.FlagWizard)
	addServerVerbTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
	store.AddVerb(0, dbstore.NewVerb([]string{"handle_uncaught_error"}, 2,
		dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "this"},
		[]string{"return 1;"}))
	store.AddVerb(0, dbstore.NewVerb([]string{"forkboom"}, 2,
		dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "this"},
		[]string{"fork (0)", `  raise(E_INVARG, "custom uncaught message");`, "endfork", "return 1;"}))

	s := NewRuntime(store)
	t.Cleanup(s.Stop)
	s.SetTracebackSender(func(types.ObjID, types.Result, *metrics.Command) {})
	records := captureRecords(t, func() {
		if _, err := s.RunServerVerbTask(0, "forkboom", nil, 2); err != nil {
			t.Fatalf("run forkboom: %v", err)
		}
		s.ProcessReadyTasks()
	})

	got := uncaughtRecords(t, records)["forkboom"]
	if len(got) != 1 {
		t.Fatalf("want 1 uncaught-exception record for the fork, got %d (%#v)", len(got), records)
	}
	rec := got[0]
	if rec["level"] != "WARN" || rec["handled"] != true || rec["forked"] != true {
		t.Errorf("level/handled/forked = %v/%v/%v, want WARN/true/true", rec["level"], rec["handled"], rec["forked"])
	}
	if rec["error"] != "E_INVARG" || rec["error_msg"] != "custom uncaught message" {
		t.Errorf("error/error_msg = %v/%v, want E_INVARG/the raise() message", rec["error"], rec["error_msg"])
	}
}

// When #0:handle_uncaught_error itself fails, both the handler's failure and the
// original (now unhandled) error are logged, each once.
func TestFailingUncaughtHandlerLogsBothErrors(t *testing.T) {
	store := dbstore.NewStore()
	addServerVerbTestObject(t, store, 0, dbstore.FlagWizard)
	addServerVerbTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
	store.AddVerb(0, dbstore.NewVerb([]string{"handle_uncaught_error"}, 2,
		dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "this"},
		[]string{`x = 1 + "a";`}))
	store.AddVerb(0, dbstore.NewVerb([]string{"boom"}, 2,
		dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "this"},
		[]string{`raise(E_INVARG);`}))

	s := NewRuntime(store)
	t.Cleanup(s.Stop)
	s.SetTracebackSender(func(types.ObjID, types.Result, *metrics.Command) {})
	records := captureRecords(t, func() {
		if _, err := s.RunServerVerbTask(0, "boom", nil, 2); err != nil {
			t.Fatalf("run boom: %v", err)
		}
	})

	byVerb := uncaughtRecords(t, records)
	if got := byVerb["boom"]; len(got) != 1 || got[0]["level"] != "ERROR" || got[0]["handled"] != false {
		t.Errorf("original error records = %#v, want one unhandled ERROR", got)
	}
	if got := byVerb["handle_uncaught_error"]; len(got) != 1 || got[0]["error"] != "E_TYPE" {
		t.Errorf("handler failure records = %#v, want one E_TYPE record", got)
	}
}

func TestUncaughtForkInvokesDatabaseErrorHandler(t *testing.T) {
	store := dbstore.NewStore()
	addServerVerbTestObject(t, store, 0, dbstore.FlagWizard)
	addServerVerbTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
	if errCode := store.DirectTxn().DefineProperty(0, "handled_args", dbstore.NewProperty(
		types.NewEmptyList(), 2,
		dbstore.PropRead|dbstore.PropWrite, false, true,
	)); errCode != types.E_NONE {
		t.Fatalf("define handled_args: %v", errCode)
	}
	store.AddVerb(0, dbstore.NewVerb([]string{"handle_uncaught_error"}, 2,
		dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "this"},
		[]string{"this.handled_args = args;", "return 1;"}))
	store.AddVerb(0, dbstore.NewVerb([]string{"forkboom"}, 2,
		dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "this"},
		[]string{"fork (0)", `  raise(E_INVARG, "custom uncaught message", {7, 8});`, "endfork", "return 1;"}))

	s := NewRuntime(store)
	t.Cleanup(s.Stop)
	fallbacks := 0
	s.SetTracebackSender(func(types.ObjID, types.Result, *metrics.Command) {
		fallbacks++
	})
	if _, err := s.RunServerVerbTask(0, "forkboom", nil, 2); err != nil {
		t.Fatalf("run forkboom: %v", err)
	}
	s.ProcessReadyTasks()

	handledArgs, errCode := store.DirectTxn().PropertyValue(0, "handled_args")
	if errCode != types.E_NONE {
		t.Fatalf("read handled_args: %v", errCode)
	}
	if handledArgs.Type() != types.TYPE_LIST || len(handledArgs.Elements()) != 5 {
		t.Fatalf("handle_uncaught_error args = %s, want five-element list", handledArgs.String())
	}
	if got := handledArgs.Elements()[0]; got.Type() != types.TYPE_ERR || got.ErrCode() != types.E_INVARG {
		t.Errorf("error code argument = %s, want E_INVARG", got.String())
	}
	if got := handledArgs.Elements()[1]; got.Type() != types.TYPE_STR || got.Str() != "custom uncaught message" {
		t.Errorf("message argument = %s, want %q", got.String(), "custom uncaught message")
	}
	wantValue := types.NewList([]types.Value{types.NewInt(7), types.NewInt(8)})
	if got := handledArgs.Elements()[2]; !got.Equal(wantValue) {
		t.Errorf("value argument = %s, want %s", got.String(), wantValue.String())
	}
	if got := handledArgs.Elements()[3]; got.Type() != types.TYPE_LIST || len(got.Elements()) == 0 {
		t.Errorf("stack argument = %s, want non-empty list", got.String())
	} else {
		frame := got.Elements()[0]
		if frame.Type() != types.TYPE_LIST || len(frame.Elements()) < 3 {
			t.Errorf("first stack frame = %s, want six-field list", frame.String())
		} else if programmer := frame.Elements()[2]; programmer.Type() != types.TYPE_OBJ || programmer.Obj() != 2 {
			t.Errorf("first stack frame programmer = %s, want #2", programmer.String())
		}
	}
	if got := handledArgs.Elements()[4]; got.Type() != types.TYPE_LIST || len(got.Elements()) == 0 {
		t.Errorf("formatted argument = %s, want non-empty list", got.String())
	}
	if fallbacks != 0 {
		t.Fatalf("fallback traceback sends = %d, want 0 after truthy handler", fallbacks)
	}
}

func TestUncaughtHandlerReceivesRaisedCode(t *testing.T) {
	for _, tc := range []struct {
		name  string
		raise string
		code  types.Value
		msg   string
		value types.Value
	}{
		{"integer", `raise(123, "boom", 42);`, types.NewInt(123), "boom", types.NewInt(42)},
		{"string", `raise("oops", "msg", {9});`, types.NewStr("oops"), "msg", types.NewList([]types.Value{types.NewInt(9)})},
		{"defaults", `raise(123);`, types.NewInt(123), "123", types.NewInt(0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := dbstore.NewStore()
			addServerVerbTestObject(t, store, 0, dbstore.FlagWizard)
			addServerVerbTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
			if errCode := store.DirectTxn().DefineProperty(0, "handled_args", dbstore.NewProperty(
				types.NewEmptyList(), 0, dbstore.PropRead|dbstore.PropWrite, false, true,
			)); errCode != types.E_NONE {
				t.Fatalf("define handled_args: %v", errCode)
			}
			admissionVerb(t, store, "handle_uncaught_error", "this.handled_args = args[1..3];", "return 1;")
			admissionVerb(t, store, "boom", tc.raise)
			s := NewRuntime(store)
			t.Cleanup(s.Stop)
			if _, err := s.RunServerVerbTask(0, "boom", nil, 2); err != nil {
				t.Fatalf("run boom: %v", err)
			}
			got, errCode := store.DirectTxn().PropertyValue(0, "handled_args")
			if errCode != types.E_NONE {
				t.Fatalf("read handled_args: %v", errCode)
			}
			want := types.NewList([]types.Value{tc.code, types.NewStr(tc.msg), tc.value})
			if !got.Equal(want) {
				t.Errorf("handle_uncaught_error args[1..3] = %s, want %s", got, want)
			}
		})
	}
}

func TestTruthyTaskTimeoutHandlerSuppressesGenericExceptionFallback(t *testing.T) {
	store := dbstore.NewStore()
	addServerVerbTestObject(t, store, 0, dbstore.FlagWizard)
	addServerVerbTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
	if errCode := store.DirectTxn().DefineProperty(0, "timeout_args", dbstore.NewProperty(
		types.NewEmptyList(), 2,
		dbstore.PropRead|dbstore.PropWrite, false, true,
	)); errCode != types.E_NONE {
		t.Fatalf("define timeout_args: %v", errCode)
	}
	store.AddVerb(0, dbstore.NewVerb([]string{"handle_task_timeout"}, 2,
		dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "this"},
		[]string{"this.timeout_args = args;", "return 1;"}))
	spinCode := []string{"while (1)", "endwhile"}
	store.AddVerb(0, dbstore.NewVerb([]string{"spin"}, 2,
		dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "this"}, spinCode))

	s := NewRuntime(store)
	t.Cleanup(s.Stop)
	program, diagnostics := s.registry.Compiler().CompileMOO(spinCode)
	if len(diagnostics) != 0 {
		t.Fatalf("compile spin: %v", diagnostics)
	}
	timeoutTask := NewTaskFull(1, 2, program, 20, 1)
	s.populateContextDependencies(timeoutTask.Context)
	timeoutTask.Programmer = 2
	timeoutTask.This = 0
	timeoutTask.Caller = 2
	timeoutTask.VerbName = "spin"
	timeoutTask.VerbLoc = 0
	timeoutTask.IsForked = true
	timeoutTask.Kind = task.TaskForked

	fallbacks := 0
	s.SetTracebackSender(func(types.ObjID, types.Result, *metrics.Command) {
		fallbacks++
	})
	if err := s.runTask(timeoutTask); err != nil {
		t.Fatalf("run timeout task: %v", err)
	}

	timeoutArgs, errCode := store.DirectTxn().PropertyValue(0, "timeout_args")
	if errCode != types.E_NONE {
		t.Fatalf("read timeout_args: %v", errCode)
	}
	if timeoutArgs.Type() != types.TYPE_LIST || len(timeoutArgs.Elements()) != 3 {
		t.Fatalf("handle_task_timeout args = %s, want three-element list", timeoutArgs.String())
	}
	if got := timeoutArgs.Elements()[0]; got.Type() != types.TYPE_STR || got.Str() != "ticks" {
		t.Errorf("resource argument = %s, want ticks", got.String())
	}
	if fallbacks != 0 {
		t.Fatalf("fallback traceback sends = %d, want 0 after truthy timeout handler", fallbacks)
	}
}

func TestUncaughtReportingUsesStructuredExceptionReason(t *testing.T) {
	for _, tc := range []struct {
		name     string
		reason   types.ExceptionReason
		resource string
		line     string
	}{
		{name: "ordinary"},
		{name: "tick budget", reason: types.ExceptionReasonTickBudget, resource: "ticks", line: "Task ran out of ticks"},
		{name: "seconds budget", reason: types.ExceptionReasonSecondsBudget, resource: "seconds"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := dbstore.NewStore()
			addServerVerbTestObject(t, store, 0, dbstore.FlagWizard)
			addServerVerbTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
			for _, property := range []string{"handled_args", "timeout_args"} {
				if errCode := store.DirectTxn().DefineProperty(0, property, dbstore.NewProperty(
					types.NewEmptyList(), 2, dbstore.PropRead|dbstore.PropWrite, false, true,
				)); errCode != types.E_NONE {
					t.Fatalf("define %s: %v", property, errCode)
				}
			}
			admissionVerb(t, store, "handle_uncaught_error", "this.handled_args = args;", "return 0;")
			admissionVerb(t, store, "handle_task_timeout", "this.timeout_args = args;", "return 0;")
			s := NewRuntime(store)
			t.Cleanup(s.Stop)

			eval := NewTaskFull(1, 2, nil, 100, 5)
			eval.VerbName = "eval"
			s.populateContextDependencies(eval.Context)
			const message = "ordinary recursion error"
			payload := types.NewInt(17)
			result := types.Err(types.E_MAXREC)
			if tc.reason == types.ExceptionReasonUnknown {
				result = types.Raise(types.NewErr(types.E_MAXREC), message, payload)
			}
			result.Reason = tc.reason
			result.CallStack = []types.ActivationFrame{{Verb: "probe", Programmer: 2, Player: 2, LineNumber: 4}}
			var lines []string
			var tracebacks int
			s.SetTaskLineSender(func(_ types.ObjID, line string, _ *metrics.Command) {
				lines = append(lines, line)
			})
			s.SetTracebackSender(func(types.ObjID, types.Result, *metrics.Command) {
				tracebacks++
			})
			records := captureRecords(t, func() {
				s.reportUncaughtException(eval, nil, result, 0, 0, lagReport{}, false)
			})

			readArgs := func(name string) []types.Value {
				t.Helper()
				value, errCode := store.DirectTxn().PropertyValue(0, name)
				if errCode != types.E_NONE || value.Type() != types.TYPE_LIST {
					t.Fatalf("read %s: %s (%v)", name, value, errCode)
				}
				return value.Elements()
			}
			errorArgs, timeoutArgs := readArgs("handled_args"), readArgs("timeout_args")
			if tc.resource == "" {
				if len(timeoutArgs) != 0 || len(errorArgs) != 5 ||
					!errorArgs[0].Equal(types.NewErr(types.E_MAXREC)) ||
					!errorArgs[1].Equal(types.NewStr(message)) ||
					!errorArgs[2].Equal(payload) {
					t.Fatalf("ordinary hook args = %v, timeout hook args = %v", errorArgs, timeoutArgs)
				}
			} else {
				if len(errorArgs) != 0 || len(timeoutArgs) != 3 ||
					!timeoutArgs[0].Equal(types.NewStr(tc.resource)) || len(timeoutArgs[1].Elements()) != 1 ||
					!strings.Contains(timeoutArgs[2].String(), "line 4") {
					t.Fatalf("timeout hook args = %v, ordinary hook args = %v", timeoutArgs, errorArgs)
				}
			}
			if tc.line == "" {
				if len(lines) != 0 || tracebacks != 1 {
					t.Errorf("fallback lines = %v, tracebacks = %d, want one traceback", lines, tracebacks)
				}
			} else if len(lines) != 1 || lines[0] != tc.line || tracebacks != 0 {
				t.Errorf("fallback lines = %v, tracebacks = %d, want line %q", lines, tracebacks, tc.line)
			}
			var wantReason any
			if tc.resource != "" {
				wantReason = tc.reason.String()
			}
			if len(records) != 1 || records[0]["error"] != "E_MAXREC" ||
				records[0]["error_msg"] != result.ErrorMessage() || records[0]["error_reason"] != wantReason {
				t.Errorf("exception records = %#v, want one E_MAXREC with reason %v", records, wantReason)
			}
		})
	}
}
