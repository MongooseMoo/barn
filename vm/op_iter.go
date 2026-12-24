package vm

import (
	"strings"
	"unicode/utf8"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// Lazy loops retain the original collection. Saved column bytecode still
// expects materialized map and string columns.
// All state remains ordinary Values, so suspension, GC roots, and checkpoint
// persistence use the same mechanisms as other compiler temporaries.
func (vm *VM) executeIterPrepColumns(lazy bool) error {
	container := vm.Pop()
	if lazy && (container.Type() == types.TYPE_STR || container.Type() == types.TYPE_MAP) {
		vm.Push(types.NewInt(int64(container.IterationLen())))
		vm.Push(container)
		vm.Push(types.NewInt(0))
		return nil
	}
	values, keys, code := container.IterationColumns()
	if code != types.E_NONE {
		if frame := vm.CurrentFrame(); frame == nil || frame.VerbDebug {
			return typeMismatchError(container.Type(), types.TYPE_STR, types.TYPE_LIST, types.TYPE_MAP)
		}
		values = types.NewList(nil)
		keys = types.NewInt(0)
	}
	if lazy {
		vm.Push(types.NewInt(int64(values.Len())))
	}
	vm.Push(values)
	vm.Push(keys)
	return nil
}

func (vm *VM) executeForListLoadValue() error {
	valuesSlot := vm.fetchLocal()
	cursorSlot := vm.fetchLocal()
	valueSlot := vm.fetchLocal()
	return vm.loadIterationValue(vm.CurrentFrame(), valuesSlot, cursorSlot, valueSlot)
}

func (vm *VM) loadIterationValue(frame *StackFrame, valuesSlot, cursorSlot, valueSlot int) error {
	values := frame.Locals[valuesSlot]
	value, _, err := iterationValue(frame, values, cursorSlot)
	if err != nil {
		return err
	}
	vm.releaseLocal(frame.Locals[valueSlot])
	frame.setLocal(valueSlot, value)
	return nil
}

func (vm *VM) executeForListLoadColumns() error {
	valuesSlot := vm.fetchLocal()
	cursorSlot := vm.fetchLocal()
	valueSlot := vm.fetchLocal()
	indexSlot := vm.fetchLocal()
	keysSlot := vm.fetchLocal()
	return vm.loadColumns(vm.CurrentFrame(), valuesSlot, cursorSlot, valueSlot, indexSlot, keysSlot)
}

func (vm *VM) loadColumns(frame *StackFrame, valuesSlot, cursorSlot, valueSlot, indexSlot, keysSlot int) error {
	values, keys := frame.Locals[valuesSlot], frame.Locals[keysSlot]
	value, key, err := iterationValue(frame, values, cursorSlot)
	if err != nil {
		return err
	}
	switch {
	case values.Type() == types.TYPE_STR:
		key = types.NewInt(keys.Int() + 1)
		frame.Locals[keysSlot] = key
	case keys.Type() == types.TYPE_LIST:
		key = keys.Get(int(key.Int()))
	}
	// Capture both values before overwriting either local. Duplicate variable
	// names are legal; the key/index assignment must win, as in the pair opcode.
	vm.releaseLocal(frame.Locals[valueSlot])
	vm.releaseLocal(frame.Locals[indexSlot])
	frame.setLocal(valueSlot, value)
	frame.setLocal(indexSlot, key)
	return nil
}

var singleByteStrings = func() (values [256]types.Value) {
	for i := range values {
		values[i] = types.NewStr(string([]byte{byte(i)}))
	}
	return
}()

// A string cursor names the first byte on entry and the last byte during the
// body. The ordinary loop increment advances it to the next initial byte.
func iterationValue(frame *StackFrame, values types.Value, cursorSlot int) (value, key types.Value, err error) {
	index := frame.Locals[cursorSlot]
	cursor := index.Int()
	switch values.Type() {
	case types.TYPE_LIST:
		return values.Get(int(cursor)), index, nil
	case types.TYPE_MAP:
		key, value, ok := frame.mapIterator.PairAt(values, int(cursor))
		if !ok {
			return types.None, types.None, newMooError(types.E_RANGE, "invalid map iterator cursor")
		}
		return value, key, nil
	case types.TYPE_STR:
		if cursor < 1 || cursor > int64(values.Len()) {
			return types.None, types.None, newMooError(types.E_RANGE, "invalid string iterator cursor")
		}
		text := values.Str()
		start := int(cursor) - 1
		_, width := utf8.DecodeRuneInString(text[start:])
		if width == 1 {
			return singleByteStrings[text[start]], index, nil
		}
		end := start + width
		frame.Locals[cursorSlot] = types.NewInt(int64(end))
		return types.NewStr(strings.Clone(text[start:end])), index, nil
	default:
		return types.None, types.None, newMooError(types.E_TYPE, "invalid for loop iterator")
	}
}

// executeIterPrep handles saved OP_ITER_PREP bytecode's pair representation.
//
// Bytecode format: OP_ITER_PREP <hasIndex:byte>
//
// Pops the container from the stack.
// Pushes two values: the normalized list and an isPairs flag (1 = pairs, 0 = plain).
//
// Behavior by type:
//   - List + no index: push list as-is, push 0
//   - List + has index: push list of {element, position} pairs, push 1
//   - Map (always): sort pairs by key, push list of {value, key} pairs, push 1
//   - String + no index: push list of single-char strings, push 0
//   - String + has index: push list of {char, position} pairs, push 1
//   - Other: E_TYPE in debug verbs; otherwise skip the loop
func (vm *VM) executeIterPrep(hasIndex bool) error {
	container := vm.Pop()

	switch container.Type() {
	case types.TYPE_LIST:
		if hasIndex {
			// Wrap each element in {element, 1-based-index}
			elements := make([]types.Value, container.Len())
			for i := 1; i <= container.Len(); i++ {
				pair := types.NewList([]types.Value{container.Get(i), types.NewInt(int64(i))})
				elements[i-1] = pair
			}
			vm.Push(types.NewList(elements))
			vm.Push(types.NewInt(1))
		} else {
			// Pass through as-is
			vm.Push(container)
			vm.Push(types.NewInt(0))
		}

	case types.TYPE_MAP:
		// Tree order (Toast iterates the rbtree; no re-sort), {value, key} pairs
		pairs := container.Pairs()
		elements := make([]types.Value, len(pairs))
		for i, pair := range pairs {
			// pair[0] = key, pair[1] = value
			elements[i] = types.NewList([]types.Value{pair[1], pair[0]})
		}
		vm.Push(types.NewList(elements))
		vm.Push(types.NewInt(1))

	case types.TYPE_STR:
		// Each character keeps its raw bytes, so invalid bytes survive iteration.
		chars := types.SplitChars(container.Str())
		if hasIndex {
			// Produce {char, 1-based-index} pairs
			elements := make([]types.Value, len(chars))
			for i, c := range chars {
				pair := types.NewList([]types.Value{types.NewStr(c), types.NewInt(int64(i + 1))})
				elements[i] = pair
			}
			vm.Push(types.NewList(elements))
			vm.Push(types.NewInt(1))
		} else {
			// Convert to list of single-char strings
			elements := make([]types.Value, len(chars))
			for i, c := range chars {
				elements[i] = types.NewStr(c)
			}
			vm.Push(types.NewList(elements))
			vm.Push(types.NewInt(0))
		}

	default:
		if frame := vm.CurrentFrame(); frame != nil && !frame.VerbDebug {
			// A non-debug for loop skips a non-iterable value. Supply both
			// results expected by the lowered loop setup; the generic error
			// path pushes only one value and would unbalance the stack.
			vm.Push(types.NewList(nil))
			vm.Push(types.NewInt(0))
			return nil
		}
		return typeMismatchError(container.Type(), types.TYPE_STR, types.TYPE_LIST, types.TYPE_MAP)
	}

	return nil
}

// executeScatter handles OP_SCATTER, Toast's EOP_SCATTER (execute.cc): it pops
// the list and binds every target in one instruction, before any optional
// target's default expression runs.
//
// Bytecode format: OP_SCATTER <targets:byte> <required:byte> <rest:byte>, then
// per target <local:byte> <optional:byte>. Rest is the 1-based position of the
// @rest target, or targets+1 when there is none.
//
// A list shorter than the required targets, or longer than the targets when
// there is no @rest, is E_ARGS. The elements beyond the required ones go to
// the optional targets from the left; an optional target left without one
// keeps its value, and the compiled code after this instruction gives it its
// default. @rest takes what the other targets leave.
func (vm *VM) executeScatter() error {
	targets := int(vm.FetchByte())
	required := int(vm.FetchByte())
	rest := int(vm.FetchByte())
	frame := vm.CurrentFrame()
	// A local and an optional flag per target; the local is a uint16 behind
	// OP_WIDE_LOCALS.
	stride := 2
	if vm.wideLocals {
		stride = 3
	}
	operands := frame.Program.Code[frame.IP : frame.IP+stride*targets]
	frame.IP += stride * targets
	hasRest := rest <= targets

	val := vm.Pop()
	if val.Type() != types.TYPE_LIST {
		// Toast: PUSH_TYPE_MISMATCH(1, list.type, TYPE_LIST) (execute.cc
		// EOP_SCATTER), so the value is {{132}, got type code}.
		return typeMismatchError(val.Type(), types.TYPE_LIST)
	}

	elements := val.Elements()
	length := len(elements)
	// Toast raises E_ARGS with its default message for either count mismatch.
	if length < required || (!hasRest && length > targets) {
		return MooError{Code: types.E_ARGS}
	}

	available := length - required
	restLength := 0
	if hasRest && length >= targets {
		restLength = length - targets + 1
	}
	offset := 0
	for position := 1; position <= targets; position++ {
		at := stride * (position - 1)
		local := int(operands[at])
		if stride == 3 {
			local = int(operands[at])<<8 | int(operands[at+1])
		}
		optional := operands[at+stride-1] != 0
		var value types.Value
		switch {
		case position == rest:
			first := position + offset
			value = val.Slice(first, first+restLength-1)
			offset += restLength - 1
		case optional && available == 0:
			offset--
			continue
		default:
			if optional {
				available--
			}
			value = elements[position+offset-1]
		}
		vm.releaseLocal(frame.Locals[local])
		frame.setLocal(local, value)
	}
	return nil
}

// SetLocalByName sets a local variable in a stack frame by name.
// Looks up the name in the program's VarNames table and sets the corresponding
// slot in frame.Locals. Command variables absent from source locals are retained
// separately for inheritance by callees; other absent names are ignored.
func SetLocalByName(frame *StackFrame, prog *bytecode.Program, name string, value types.Value) {
	for i, varName := range prog.VarNames {
		if strings.EqualFold(varName, name) {
			frame.setLocal(i, value)
			return
		}
	}
	for index, commandName := range task.CommandVariableNames {
		if strings.EqualFold(name, commandName) {
			if frame.commandSource != nil {
				if frame.commandSource != &frame.CommandEnvironment {
					frame.CommandEnvironment = *frame.commandSource
				}
				frame.commandSource = &frame.CommandEnvironment
				if value.CouldHoldFinalizable() {
					frame.commandSource = nil
				}
			}
			frame.CommandEnvironment[index] = value
			frame.noteFinalizationRoot(value)
			return
		}
	}
}

// SetLocalBySlot sets a compiler-resolved, one-based local slot. A zero slot
// means the program does not reference that built-in variable.
func SetLocalBySlot(frame *StackFrame, slot int, value types.Value) {
	if slot != 0 {
		frame.setLocal(slot-1, value)
	}
}
