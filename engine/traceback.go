package engine

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"log/slog"
	"strings"

	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// tbFrame is one verb activation as it appears in a logged traceback. The JSON
// tags are the contract read by log tooling, so an agent can reconstruct the
// call chain without parsing the rendered text.
type tbFrame struct {
	VerbLoc    types.ObjID `json:"verbloc"`
	Verb       string      `json:"verb"`
	This       types.ObjID `json:"this"`
	Player     types.ObjID `json:"player"`
	Programmer types.ObjID `json:"programmer"`
	Line       int         `json:"line"`
	Source     string      `json:"source,omitempty"`
	Eval       bool        `json:"eval,omitempty"`
}

// tbFrames converts a call stack into loggable frames, most recent first —
// the same order, and the same verb naming, the rendered traceback uses.
func tbFrames(stack []types.ActivationFrame) []tbFrame {
	frames := make([]tbFrame, 0, len(stack))
	for i := len(stack) - 1; i >= 0; i-- {
		frame := &stack[i]

		// Match FormatTraceback's naming: the stored name spec, or the eval marker.
		verbName := frame.Verb
		if storedVerb := frame.TracebackVerb(); storedVerb != "" {
			verbName = storedVerb
		}
		if frame.IsEvalFrame {
			verbName = "Input to EVAL"
		}

		frames = append(frames, tbFrame{
			VerbLoc:    frame.VerbLoc,
			Verb:       verbName,
			This:       frame.This,
			Player:     frame.Player,
			Programmer: frame.Programmer,
			Line:       frame.LineNumber,
			Source:     frame.SourceLine,
			Eval:       frame.IsEvalFrame,
		})
	}
	return frames
}

// tracebackAttrs describes an error and its call stack. A traceback is logged
// as a single record — one event, one line — because separate lines per frame
// interleave with other tasks' output and cannot be reassembled afterwards.
func tracebackAttrs(result types.Result, stack []types.ActivationFrame) []any {
	message := result.ErrorMessage()
	code := types.NewErr(result.Error).String()
	frames := tbFrames(stack)
	attrs := []any{
		slog.String("error", code),
		slog.String("error_msg", message),
		slog.String("traceback", strings.Join(task.FormatTraceback(stack, message), "\n")),
		slog.Any("frames", frames),
		slog.String("fingerprint", tracebackFingerprint(code, frames)),
	}
	if result.Reason != types.ExceptionReasonUnknown {
		attrs = append(attrs, slog.String("error_reason", result.Reason.String()))
	}
	return attrs
}

// The on-disk encoding is a length-prefixed error code followed by frames in
// traceback order. Each frame encodes its verb location, length-prefixed verb
// name, then a tag (1 for source text, 0 for fallback line number) and its
// payload. Integers and string byte lengths are eight bytes, big-endian.
func tracebackFingerprint(code string, frames []tbFrame) string {
	data := appendFingerprintString(nil, code)
	for _, frame := range frames {
		data = binary.BigEndian.AppendUint64(data, uint64(frame.VerbLoc))
		data = appendFingerprintString(data, frame.Verb)
		if frame.Source != "" {
			data = appendFingerprintString(append(data, 1), frame.Source)
		} else {
			data = binary.BigEndian.AppendUint64(append(data, 0), uint64(frame.Line))
		}
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:8])
}

func appendFingerprintString(data []byte, value string) []byte {
	data = binary.BigEndian.AppendUint64(data, uint64(len(value)))
	return append(data, value...)
}

// SendTracebackToPlayer sends a formatted traceback through the server-owned output hook.
func (s *Runtime) SendTracebackToPlayer(player types.ObjID, result types.Result, diagnostic *metrics.Command) {
	if s.tracebackSender != nil {
		s.tracebackSender(player, result, diagnostic)
		return
	}

	attrs := append([]any{slog.Int64("player", int64(player))}, tracebackAttrs(result, result.CallStack)...)
	slog.Error("traceback (no output hook configured)", attrs...)
}

// logTraceback logs a task's uncaught exception to the server log. The stack is
// supplied by the caller so that the log records the same activation stack the
// player is shown — the task's live stack has already unwound by this point.
// An error a database hook handled logs at WARN, an unhandled one at ERROR.
func (s *Runtime) logTraceback(t *Task, result types.Result, stack []types.ActivationFrame, handled bool, attemptTicks, executedTicks int64) {
	level := slog.LevelError
	if handled {
		level = slog.LevelWarn
	}
	attrs := append([]any{
		slog.Int64("task_id", t.ID),
		slog.Int64("this", int64(t.This)),
		slog.String("verb", t.VerbName),
		slog.Bool("forked", t.IsForked),
		slog.Bool("handled", handled),
	}, tracebackAttrs(result, stack)...)
	if t.replayNote != "" {
		attrs = append(attrs, slog.String("replay", t.replayNote))
	}
	if result.Error == types.E_MAXREC {
		tickLimit, secondsLimit, spent, clock := t.ExecutionBudgetUsage()
		attrs = append(attrs, slog.Int64("attempt_ticks", attemptTicks),
			slog.Int64("slice_executed_ticks", executedTicks), slog.Int64("tick_limit", tickLimit),
			slog.Float64("seconds_limit", secondsLimit))
		if clock != "" {
			attrs = append(attrs, slog.Float64("execution_seconds", spent.Seconds()), slog.String("execution_clock", clock))
		}
	}
	slog.Log(context.Background(), level, "uncaught exception", attrs...)
}

// logCallVerbTraceback logs an uncaught exception from a synchronous verb call.
// E_VERBNF is not logged because it's the normal case for optional hook verbs
func (s *Runtime) logCallVerbTraceback(objID types.ObjID, verbName string, result types.Result, player types.ObjID) {
	if result.Error == types.E_VERBNF {
		return // Verb not found is expected for optional hooks
	}
	// Hook errors can carry caller input, including login payloads. Keep the
	// native reason for the message without logging that exception value.
	result.Val = types.None
	s.uncaughtExceptions.Add(1)
	attrs := append([]any{
		slog.Int64("this", int64(objID)),
		slog.String("verb", verbName),
		slog.Int64("player", int64(player)),
	}, tracebackAttrs(result, result.CallStack)...)
	slog.Error("verb call exception", attrs...)
}
