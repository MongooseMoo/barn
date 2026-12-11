package task

import (
	"unsafe"

	"github.com/MongooseMoo/barn/types"
)

// queuedTaskBytesLocked estimates a queued task's retained state using Barn's
// task and activation sizes and the existing MOO value accounting. Like Toast,
// it charges shared code to each task. State has the root program and saved
// locals, but interpreter operand stacks and nested programs are VM-owned.
func (t *State) queuedTaskBytesLocked(topFrame *types.ActivationFrame) int64 {
	total := int(unsafe.Sizeof(State{}))
	if program := t.Program; program != nil {
		total += int(unsafe.Sizeof(*program)) + len(program.Code)
		for _, value := range program.Constants {
			total += types.ValueBytes(value)
		}
		for _, name := range program.VarNames {
			total += len(name) + 1
		}
	}
	if t.Status == TaskRunning || len(t.CallStack) == 0 {
		total += queuedActivationBytes(topFrame)
	} else {
		for i := range t.CallStack {
			total += queuedActivationBytes(&t.CallStack[i])
		}
	}
	if t.ForkInfo != nil && !t.started && topFrame.RuntimeVariableSnapshot == nil && topFrame.RuntimeVariables.Type() != types.TYPE_MAP {
		for _, value := range t.ForkInfo.Variables {
			total += types.ValueBytes(value)
		}
	}
	return int64(total)
}

func queuedActivationBytes(frame *types.ActivationFrame) int {
	total := int(unsafe.Sizeof(types.ActivationFrame{})) + len(frame.Verb) + 1
	total += types.ListBytes(frame.Args) + types.ValueBytes(frame.ThisValue)
	if snapshot := frame.RuntimeVariableSnapshot; snapshot != nil {
		for _, value := range snapshot.Values {
			total += types.ValueBytes(value)
		}
	} else if frame.RuntimeVariables.Type() == types.TYPE_MAP {
		total += types.ValueBytes(frame.RuntimeVariables)
	}
	return total
}
