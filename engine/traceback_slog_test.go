package engine

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// captureRecords installs a JSON logger as the default and returns the records
// it collected. The default logger is restored when the test ends.
func captureRecords(t *testing.T, emit func()) []map[string]any {
	t.Helper()

	var buf bytes.Buffer
	prior := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prior) })

	emit()

	var records []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line is not valid JSON: %v (%q)", err, line)
		}
		records = append(records, rec)
	}
	return records
}

// sampleStack is a two-deep call stack: #2:look called #10:look_self.
func sampleStack() []types.ActivationFrame {
	return []types.ActivationFrame{
		{
			This: 2, ThisValue: types.None, VerbLoc: 2, Verb: "look", StoredVerb: "look",
			Player: 2, Programmer: 2, LineNumber: 12, SourceLine: "this:look_self();",
		},
		{
			This: 10, ThisValue: types.None, VerbLoc: 10, Verb: "look_self", StoredVerb: "look_self",
			Player: 2, Programmer: 2, LineNumber: 3, SourceLine: `x = 1 + "a";`,
		},
	}
}

func TestLoggedTracebackFingerprint(t *testing.T) {
	const pinned = "fb66a3c7e680cb87"
	s := &Runtime{}
	stack := []types.ActivationFrame{
		{VerbLoc: types.ObjNothing, Verb: "internal_eval", IsEvalFrame: true, LineNumber: 9},
		{VerbLoc: 42, Verb: "look", StoredVerb: "look* here", LineNumber: 21, SourceLine: "raise(E_TYPE);"},
	}
	tk := &Task{State: task.State{ID: 7, This: 100}}
	result := types.Result{Error: types.E_TYPE, CallStack: stack}
	records := captureRecords(t, func() {
		s.logTraceback(tk, result, stack, false, 0, 0)
		tk.ID, tk.This = 8, 200
		for i := range stack {
			stack[i].This, stack[i].Player, stack[i].Programmer = 200, 9, 17
		}
		s.logTraceback(tk, result, stack, false, 0, 0)

		stack[1].LineNumber++
		s.logCallVerbTraceback(tk.This, "look", result, 9)
		s.SendTracebackToPlayer(9, result, nil)

		stack[1].SourceLine = "return raise(E_TYPE);"
		s.logTraceback(tk, result, stack, false, 0, 0)
		stack[1].SourceLine = "raise(E_TYPE);"
		stack[0].LineNumber++
		s.logTraceback(tk, result, stack, false, 0, 0)
	})
	if len(records) != 6 {
		t.Fatalf("got %d records, want 6", len(records))
	}
	for i, rec := range records[:4] {
		if got := rec["fingerprint"]; got != pinned {
			t.Errorf("record %d fingerprint = %v, want %s", i, got, pinned)
		}
	}
	for i, rec := range records[4:] {
		if got, _ := rec["fingerprint"].(string); got == "" || got == pinned {
			t.Errorf("record %d fingerprint = %q, want a different fingerprint", i+4, got)
		}
	}
}

// A traceback must be one record. Split across lines, concurrent tasks interleave
// and the stack cannot be reassembled from the log afterwards.
func TestLogTracebackEmitsSingleRecord(t *testing.T) {
	s := &Runtime{}
	tk := &Task{State: task.State{ID: 42, This: 10, VerbName: "look_self", CallStack: sampleStack()}}

	records := captureRecords(t, func() { s.logTraceback(tk, types.Result{Error: types.E_TYPE}, tk.CallStack, false, 0, 0) })

	if len(records) != 1 {
		t.Fatalf("want exactly 1 record for a traceback, got %d", len(records))
	}
	rec := records[0]
	if rec["level"] != "ERROR" || rec["msg"] != "uncaught exception" {
		t.Errorf("unexpected level/msg: %#v", rec)
	}
	if rec["task_id"] != float64(42) || rec["verb"] != "look_self" || rec["this"] != float64(10) {
		t.Errorf("record does not identify the task: %#v", rec)
	}
	if rec["error"] != "E_TYPE" {
		t.Errorf("error = %v, want E_TYPE", rec["error"])
	}
	if rec["handled"] != false || rec["forked"] != false {
		t.Errorf("handled/forked = %v/%v, want false/false", rec["handled"], rec["forked"])
	}
}

// A handled error (the database's handler took it) is still logged, but at WARN,
// so `barn_logs -level error` keeps meaning "something went unhandled". The
// raise() message replaces the error code's default text.
func TestLogTracebackHandledForkedCustomMessage(t *testing.T) {
	s := &Runtime{}
	tk := &Task{State: task.State{ID: 7, This: 10, VerbName: "look_self", IsForked: true, CallStack: sampleStack()}}
	result := types.Result{
		Error: types.E_INVARG,
		Val: types.NewList([]types.Value{
			types.NewErr(types.E_INVARG), types.NewStr("custom message"), types.NewInt(0),
		}),
	}

	records := captureRecords(t, func() { s.logTraceback(tk, result, tk.CallStack, true, 0, 0) })

	if len(records) != 1 {
		t.Fatalf("want exactly 1 record, got %d", len(records))
	}
	rec := records[0]
	if rec["level"] != "WARN" || rec["msg"] != "uncaught exception" {
		t.Errorf("unexpected level/msg: %#v", rec)
	}
	if rec["handled"] != true || rec["forked"] != true {
		t.Errorf("handled/forked = %v/%v, want true/true", rec["handled"], rec["forked"])
	}
	if rec["error_msg"] != "custom message" {
		t.Errorf("error_msg = %v, want the raise() message", rec["error_msg"])
	}
}

// The logged text must be the same traceback the player sees, so the two can be
// compared directly when a report says "the player saw X".
func TestLoggedTracebackMatchesPlayerFormatting(t *testing.T) {
	s := &Runtime{}
	stack := sampleStack()
	tk := &Task{State: task.State{ID: 1, This: 10, VerbName: "look_self", CallStack: stack}}

	records := captureRecords(t, func() { s.logTraceback(tk, types.Result{Error: types.E_TYPE}, tk.CallStack, false, 0, 0) })

	want := task.FormatTracebackString(stack, types.E_TYPE)
	if got := records[0]["traceback"]; got != want {
		t.Errorf("traceback attr does not match player formatting:\n got: %q\nwant: %q", got, want)
	}
}

func TestLogTracebackReportsBudgetAbort(t *testing.T) {
	s := &Runtime{}
	stack := sampleStack()
	tk := NewTask(7, 0, 40, 5)
	tk.IsForked = true
	result := types.Result{Error: types.E_MAXREC, Reason: types.ExceptionReasonTickBudget}

	if !tk.BeginCPUExecution() {
		t.Fatal("task execution clock did not start")
	}
	tk.EndCPUExecution()
	records := captureRecords(t, func() { s.logTraceback(tk, result, stack, false, 40, 51) })
	if len(records) != 1 {
		t.Fatalf("got %d traceback records, want 1", len(records))
	}
	rec := records[0]
	if rec["error_reason"] != "tick_budget" || rec["error_msg"] != "Task ran out of ticks" {
		t.Fatalf("wrong budget diagnosis: %#v", rec)
	}
	if rec["attempt_ticks"] != float64(40) || rec["slice_executed_ticks"] != float64(51) ||
		rec["tick_limit"] != float64(40) || rec["seconds_limit"] != float64(5) {
		t.Fatalf("wrong budget counters: %#v", rec)
	}
	if seconds, ok := rec["execution_seconds"].(float64); !ok || seconds < 0 {
		t.Fatalf("charged execution seconds = %v", rec["execution_seconds"])
	}
	if clock := rec["execution_clock"]; clock != "thread_user_cpu" && clock != "elapsed_execution" {
		t.Fatalf("unexpected execution clock: %v", clock)
	}
	const firstLine = "#10:look_self (this == #10), line 3:  Task ran out of ticks"
	if traceback, ok := rec["traceback"].(string); !ok || !strings.HasPrefix(traceback, firstLine+"\n") {
		t.Fatalf("traceback = %q, want first line %q", rec["traceback"], firstLine)
	}
}

// The frames array is the machine-readable half: an agent reconstructs the call
// chain from it without parsing rendered text.
func TestTracebackFramesCarryStructuredStack(t *testing.T) {
	s := &Runtime{}
	tk := &Task{State: task.State{ID: 1, This: 10, VerbName: "look_self", CallStack: sampleStack()}}

	records := captureRecords(t, func() { s.logTraceback(tk, types.Result{Error: types.E_TYPE}, tk.CallStack, false, 0, 0) })

	frames, ok := records[0]["frames"].([]any)
	if !ok || len(frames) != 2 {
		t.Fatalf("want 2 structured frames, got %#v", records[0]["frames"])
	}

	// Most recent frame first, matching the rendered traceback's order.
	top, ok := frames[0].(map[string]any)
	if !ok {
		t.Fatalf("frame is not an object: %#v", frames[0])
	}
	if top["verb"] != "look_self" || top["verbloc"] != float64(10) || top["line"] != float64(3) {
		t.Errorf("top frame is wrong: %#v", top)
	}
	if top["source"] != `x = 1 + "a";` {
		t.Errorf("top frame lost its source line: %#v", top["source"])
	}

	caller := frames[1].(map[string]any)
	if caller["verb"] != "look" || caller["line"] != float64(12) {
		t.Errorf("caller frame is wrong: %#v", caller)
	}
}

// Printed tracebacks name a frame by its stored name spec, and the eval'd-code
// activation as "Input to EVAL". The structured frames must agree.
func TestTracebackFramesUseStoredVerbNames(t *testing.T) {
	s := &Runtime{}
	stack := []types.ActivationFrame{
		{This: 2, VerbLoc: 2, Verb: "eval", StoredVerb: "eval*-d", LineNumber: 1},
		{This: 2, VerbLoc: 2, Verb: "", LineNumber: 1, IsEvalFrame: true},
	}
	tk := &Task{State: task.State{ID: 1, CallStack: stack}}

	records := captureRecords(t, func() { s.logTraceback(tk, types.Result{Error: types.E_TYPE}, tk.CallStack, false, 0, 0) })

	frames := records[0]["frames"].([]any)
	if got := frames[0].(map[string]any)["verb"]; got != "Input to EVAL" {
		t.Errorf("eval frame verb = %v, want \"Input to EVAL\"", got)
	}
	if got := frames[1].(map[string]any)["verb"]; got != "eval*-d" {
		t.Errorf("verb = %v, want the stored name spec \"eval*-d\"", got)
	}
}

// E_VERBNF is the normal outcome for an optional hook verb; logging it would
// bury real failures in noise.
func TestCallVerbTracebackSkipsVerbNotFound(t *testing.T) {
	s := &Runtime{}

	records := captureRecords(t, func() {
		s.logCallVerbTraceback(2, "user_disconnected", types.Result{Error: types.E_VERBNF, CallStack: sampleStack()}, 2)
	})

	if len(records) != 0 {
		t.Errorf("E_VERBNF should not be logged, got %#v", records)
	}
}

func TestCallVerbTracebackLogsRealErrors(t *testing.T) {
	s := &Runtime{}
	const payload = "caller supplied error text"

	records := captureRecords(t, func() {
		result := types.Result{
			Error:     types.E_TYPE,
			Val:       types.NewList([]types.Value{types.NewErr(types.E_TYPE), types.NewStr(payload), types.None}),
			CallStack: sampleStack(),
		}
		s.logCallVerbTraceback(10, "look_self", result, 2)
	})

	if len(records) != 1 {
		t.Fatalf("want 1 record, got %d", len(records))
	}
	rec := records[0]
	if rec["msg"] != "verb call exception" || rec["verb"] != "look_self" || rec["player"] != float64(2) {
		t.Errorf("unexpected record: %#v", rec)
	}
	if rec["error_msg"] != types.E_TYPE.Message() || strings.Contains(rec["traceback"].(string), payload) {
		t.Errorf("hook traceback exposed the caller's error text: %#v", rec)
	}
	if _, ok := rec["frames"].([]any); !ok {
		t.Errorf("record is missing structured frames: %#v", rec)
	}
}
