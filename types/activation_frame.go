package types

import "strings"

// EmergencyModeVerb names the root activation Toast's emergency mode runs each
// input in (server.cc emergency_mode): {#-1, "emergency_mode", wizard, #-1,
// wizard}.
const EmergencyModeVerb = "emergency_mode"

// ActivationFrame represents a single verb call on the call stack.
// This is what callers() returns.
type ActivationFrame struct {
	This                    ObjID  // Object this verb is called on (prototype for primitives)
	ThisValue               Value  // For primitive prototype calls: the actual primitive value
	Player                  ObjID  // Player who initiated this task
	Programmer              ObjID  // Programmer (for permissions)
	Caller                  ObjID  // Object that called this verb
	Verb                    string // Verb name as invoked (callers()/task_stack())
	BuiltinCaller           string // Builtin whose continuation invoked this activation
	BuiltinPC               int
	StoredVerb              string                   // Verb's stored name spec incl. wildcards; used by printed tracebacks
	StoredVerbNames         []string                 // Lazy form used by live frames; immutable verb storage owns the backing array
	VerbLoc                 ObjID                    // Object where verb is defined
	Args                    []Value                  // Arguments passed to verb
	LineNumber              int                      // Current line number in verb
	RuntimeVariables        Value                    // Bound runtime variables in declaration order
	RuntimeVariableSnapshot *RuntimeVariableSnapshot // Immutable locals captured before suspension
	SourceLine              string                   // Source text at LineNumber (best-effort, for debugging/logging)
	ServerInitiated         bool                     // True if this is a server-invoked call (do_login_command, etc.)
	IsEvalFrame             bool                     // True if this is an eval() infrastructure frame (excluded from tracebacks)
	IsBuiltinFrame          bool                     // The builtin entry ExpandBuiltinFrames inserted below its callback
}

// ExpandBuiltinFrames inserts native continuation entries below their callback
// activations in an owned stack. The input remains the verb stack.
func ExpandBuiltinFrames(stack []ActivationFrame) []ActivationFrame {
	size := len(stack)
	for i := 1; i < len(stack); i++ {
		if stack[i].BuiltinCaller != "" {
			size++
		}
	}
	result := make([]ActivationFrame, 0, size)
	for index, frame := range stack {
		if index > 0 && frame.BuiltinCaller != "" {
			result = append(result, frame.BuiltinActivation())
		}
		frame.BuiltinCaller, frame.BuiltinPC = "", 0
		result = append(result, frame)
	}
	return result
}

// BuiltinActivation supplies the synthetic continuation entry that sits below
// this activation. Callers check whether BuiltinCaller is set first.
func (a *ActivationFrame) BuiltinActivation() ActivationFrame {
	return ActivationFrame{
		This: ObjNothing, ThisValue: None, Programmer: ObjNothing,
		VerbLoc: ObjNothing, Player: a.Player,
		Verb: a.BuiltinCaller, StoredVerb: a.BuiltinCaller,
		LineNumber: a.BuiltinPC, IsBuiltinFrame: true,
		RuntimeVariables: a.RuntimeVariables, RuntimeVariableSnapshot: a.RuntimeVariableSnapshot,
	}
}

// TracebackVerb returns the stored verb name spec without requiring callers to
// know whether the frame came from live execution or a persisted checkpoint.
func (a *ActivationFrame) TracebackVerb() string {
	if a.StoredVerb != "" {
		return a.StoredVerb
	}
	return strings.Join(a.StoredVerbNames, " ")
}

// Receiver returns the typed MOO value bound to this in the activation.
func (a *ActivationFrame) Receiver() Value {
	if !a.ThisValue.IsNone() {
		return a.ThisValue
	}
	return NewObj(a.This)
}

// ToList converts an activation frame to a MOO list for stack observers.
// Format: {this, verb_name, programmer, verb_loc, player [, line_number] [, variables]}.
// For primitive/anonymous targets, ThisValue carries the real "this" value.
func (a *ActivationFrame) ToList(includeLineNumbers, includeVariables bool) Value {
	size := 5
	if includeLineNumbers {
		size++
	}
	if includeVariables {
		size++
	}
	values := a.AppendRow(make([]Value, 0, size), includeLineNumbers)
	if includeVariables {
		values = append(values, a.RuntimeVariableMap())
	}
	return NewList(values)
}

// AppendBuiltinRow appends the elements of
// BuiltinActivation().ToList(includeLineNumbers, false) to dst.
func (a *ActivationFrame) AppendBuiltinRow(dst []Value, includeLineNumbers bool) []Value {
	dst = append(dst, NewObj(ObjNothing), NewStr(a.BuiltinCaller), NewObj(ObjNothing), NewObj(ObjNothing), NewObj(a.Player))
	if includeLineNumbers {
		dst = append(dst, NewInt(int64(a.BuiltinPC)))
	}
	return dst
}

// AppendRow appends the elements of ToList(includeLineNumbers, false) to dst.
func (a *ActivationFrame) AppendRow(dst []Value, includeLineNumbers bool) []Value {
	dst = append(dst, a.Receiver(), NewStr(a.Verb), NewObj(a.Programmer), NewObj(a.VerbLoc), NewObj(a.Player))
	if includeLineNumbers {
		dst = append(dst, NewInt(int64(a.LineNumber)))
	}
	return dst
}

// ToMap converts an activation frame to a MOO map for task_stack().
// Keys: "this", "verb", "programmer", "verb_loc", "player", "line_number".
// For primitive prototype calls, "this" is #-1 (matching Toast).
func (a *ActivationFrame) ToMap() Value {
	return NewMap([][2]Value{
		{NewStr("this"), NewObj(a.This)}, // Always use object ID (#-1 for primitives)
		{NewStr("verb"), NewStr(a.Verb)},
		{NewStr("programmer"), NewObj(a.Programmer)},
		{NewStr("verb_loc"), NewObj(a.VerbLoc)},
		{NewStr("player"), NewObj(a.Player)},
		{NewStr("line_number"), NewInt(int64(a.LineNumber))},
	})
}
