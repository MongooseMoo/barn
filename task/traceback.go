package task

import (
	"fmt"
	"strings"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// FormatTraceback formats a call stack and error into a Toast-style traceback
// Toast format:
//
//	<verb_loc>:<verb> [(this == <this>)], line <N>:  <error message>
//	... called from <verb_loc>:<verb> [(this == <this>)], line <N>
//	(End of traceback)
func FormatTraceback(stack []types.ActivationFrame, message string) []string {
	if len(stack) == 0 {
		// No stack - just show error
		return []string{
			fmt.Sprintf("(no stack):  %s", message),
			"(End of traceback)",
		}
	}

	var lines []string

	// Walk the stack from top (most recent) to bottom (oldest)
	for i := len(stack) - 1; i >= 0; i-- {
		frame := &stack[i]

		// Printed tracebacks name the frame by the verb's stored name spec
		// (e.g. "eval*-d"), not the word it was invoked with — matching Toast,
		// whose traceback uses db_verb_names while callers()/task_stack() use the
		// invoked name. The eval'd-code activation is shown as "Input to EVAL".
		verbName := frame.Verb
		if storedVerb := frame.TracebackVerb(); storedVerb != "" {
			verbName = storedVerb
		}
		if frame.IsEvalFrame {
			verbName = "Input to EVAL"
		}

		// A builtin's entry below its callback (execute.cc
		// print_error_backtrace prints it by the builtin's name).
		if frame.IsBuiltinFrame {
			lines = append(lines, fmt.Sprintf("... called from built-in function %s()", frame.Verb))
			continue
		}

		location := types.NewObj(frame.VerbLoc)
		locationText := "*anonymous*"
		if frame.VerbLoc >= dbstore.AnonymousIdentityBase {
			location = types.NewAnon(frame.VerbLoc)
		} else {
			locationText = location.String()
		}
		origin := locationText + ":" + verbName
		if location.Equal(frame.Receiver()) {
			origin += " (this == " + locationText + ")"
		}
		line := fmt.Sprintf("%s, line %d", origin, frame.LineNumber)
		if i == len(stack)-1 {
			line += ":  " + message
		} else {
			line = "... called from " + line
		}
		lines = append(lines, line)

		// Toast inserts a synthetic bf_eval marker beneath the eval'd-code
		// activation, since the error propagated out through the eval() builtin.
		// An eval() call's own builtin entry, below it, prints that line.
		if frame.IsEvalFrame && (i == 0 || !stack[i-1].IsBuiltinFrame) {
			lines = append(lines, "... called from built-in function eval()")
		}
	}

	// End of traceback marker
	lines = append(lines, "(End of traceback)")

	return lines
}

// FormatTracebackString returns the traceback as a single string with newlines
func FormatTracebackString(stack []types.ActivationFrame, err types.ErrorCode) string {
	lines := FormatTraceback(stack, err.Message())
	return strings.Join(lines, "\n")
}
