package replay

import (
	"fmt"
	"slices"

	"github.com/MongooseMoo/barn/types"
)

// Call records an ambient builtin's admitted arguments and plain result.
type Call struct {
	Name   string
	Args   []Value
	Value  *Value
	Raised bool
	Error  types.ErrorCode
}

// Tape captures or plays back ambient calls within one attempt.
type Tape struct {
	Calls    []Call
	Playback bool
	next     int
	err      error
}

func (t *Tape) Refuse(reason string) {
	if t.err == nil {
		t.err = fmt.Errorf("%s", reason)
	}
}

func (t *Tape) Record(name string, args []types.Value, result types.Result) {
	if t.err != nil {
		return
	}
	if (result.Flow != types.FlowNormal && result.Flow != types.FlowException) ||
		result.Reason != types.ExceptionReasonUnknown || result.Unreported || len(result.CallStack) != 0 {
		t.Refuse("non-value ambient builtin")
		return
	}
	if result.Val.MayHoldFinalizable() || slices.ContainsFunc(args, types.Value.MayHoldFinalizable) {
		t.Refuse("identity-bearing ambient builtin")
		return
	}
	call := Call{Name: name, Value: &Value{result.Val}, Raised: result.Flow == types.FlowException, Error: result.Error}
	call.Args = make([]Value, len(args))
	for i, arg := range args {
		call.Args[i] = Value{arg}
	}
	t.Calls = append(t.Calls, call)
}

// Next fails closed. In particular the real ambient implementation never
// runs when the tape is missing a call or the arguments have changed.
func (t *Tape) Next(name string, args []types.Value) types.Result {
	if t.err != nil {
		return types.Err(types.E_INVARG)
	}
	t.next++
	if t.next > len(t.Calls) {
		t.err = fmt.Errorf("unrecorded ambient builtin call %d (%s)", t.next, name)
		return types.Err(types.E_INVARG)
	}
	call := t.Calls[t.next-1]
	if call.Value == nil {
		t.err = fmt.Errorf("unrecorded ambient builtin result at call %d (%s)", t.next, name)
		return types.Err(types.E_INVARG)
	}
	if call.Name != name || !slices.EqualFunc(call.Args, args, func(expected Value, actual types.Value) bool {
		return expected.Identical(actual)
	}) {
		t.err = fmt.Errorf("different ambient builtin call %d (%s)", t.next, name)
		return types.Err(types.E_INVARG)
	}
	flow := types.FlowNormal
	if call.Raised {
		flow = types.FlowException
	}
	return types.Result{Val: call.Value.Value, Flow: flow, Error: call.Error}
}

func (t *Tape) Err() error {
	if t.err != nil {
		return t.err
	}
	if t.Playback && t.next < len(t.Calls) {
		return fmt.Errorf("unused ambient builtin call %d", t.next+1)
	}
	return nil
}
