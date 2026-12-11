package vm

import (
	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/types"
)

// fastListPair consumes MAKE_LIST 1, a tick-free local or constant load, and
// LIST_APPEND without allocating the singleton prefix. The encoded instructions
// are still used at tick checkpoints, under coverage, and on errors.
func (vm *VM) fastListPair(frame *StackFrame, code []byte, ip int) int {
	if len(code)-ip < 5 || code[ip+1] != 1 || code[ip+4] != byte(bytecode.OP_LIST_APPEND) || vm.SP == 0 {
		return 0
	}
	var second types.Value
	switch bytecode.OpCode(code[ip+2]) {
	case bytecode.OP_GET_VAR:
		second = frame.Locals[code[ip+3]]
		if second.IsUnbound() {
			return 0
		}
	case bytecode.OP_PUSH:
		second = frame.Program.Constants[code[ip+3]]
	default:
		return 0
	}
	first := vm.Stack[vm.SP-1]
	if len(code)-ip >= 14 && code[ip+7] == byte(bytecode.OP_LIST_APPEND) {
		if width := vm.fastIntListFive(frame, code[ip:], first, second); width != 0 {
			return width
		}
	}
	if !vm.fastTick() {
		return 0
	}
	if len(code)-ip > 5 && bytecode.OpCode(code[ip+5]) == bytecode.OP_DUP {
		if width := vm.fastRangeSetIntPair(frame, code, ip+5, first, second); width != 0 {
			return 5 + width
		}
	}
	pair := types.NewList2(first, second)
	if vm.Builtins.CheckListLimitForTask(vm.Context, pair) != types.E_NONE {
		vm.Ticks--
		return 0
	}
	vm.Stack[vm.SP-1] = pair
	return 5
}

// fastIntListFive fuses a singleton followed by four passive integer loads
// and appends. The normal instructions keep quota-error order and provide
// the original operand stack at a tick checkpoint.
func (vm *VM) fastIntListFive(frame *StackFrame, code []byte, first, second types.Value) int {
	if !first.IsInt() || !second.IsInt() {
		return 0
	}
	// Only MAKE_LIST 1 charges a tick. These loads and tail appends are free.
	ticks := vm.Ticks + 1
	if ticks >= vm.TickLimit || ticks&1023 == 0 {
		return 0
	}
	values := [5]int64{first.Int(), second.Int()}
	for i := 2; i < len(values); i++ {
		at := 2 + 3*(i-1)
		if code[at+2] != byte(bytecode.OP_LIST_APPEND) {
			return 0
		}
		var value types.Value
		switch bytecode.OpCode(code[at]) {
		case bytecode.OP_GET_VAR:
			value = frame.Locals[code[at+1]]
		case bytecode.OP_PUSH:
			value = frame.Program.Constants[code[at+1]]
		default:
			return 0
		}
		if !value.IsInt() {
			return 0
		}
		values[i] = value.Int()
	}
	list := types.NewIntList5(values)
	if vm.Builtins.CheckListLimitForTask(vm.Context, list) != types.E_NONE {
		return 0
	}
	// Integer elements have fixed positive sizes, so a fitting final result
	// proves that each intermediate append also fits.
	vm.Ticks = ticks
	vm.Stack[vm.SP-1] = list
	return 14
}

func (vm *VM) executeMakeList() error {
	count := vm.FetchByte()
	if count == 0 {
		// {} and the start of every f(@list) argument list.
		vm.Push(types.NewEmptyList())
		return nil
	}
	if count == 1 {
		// Toast's singleton opcode has no quota check.
		vm.Push(types.NewSingletonList(vm.Pop()))
		return nil
	}
	elements := vm.PopN(int(count))
	result := types.NewList(elements)
	if errCode := vm.Builtins.CheckListLimitForTask(vm.Context, result); errCode != types.E_NONE {
		return vm.quotaError("list too large")
	}
	vm.Push(result)
	return nil
}

func (vm *VM) executeMakeMap() error {
	count := vm.FetchByte()
	pairs := make([][2]types.Value, count)

	for i := int(count) - 1; i >= 0; i-- {
		val := vm.Pop()
		key := vm.Pop()
		if !types.IsValidMapKey(key) {
			return mapKeyTypeMismatch(key)
		}
		pairs[i] = [2]types.Value{key, val}
	}

	result := types.NewMap(pairs)
	if errCode := vm.Builtins.CheckMapLimitForTask(vm.Context, result); errCode != types.E_NONE {
		return vm.quotaError("map too large")
	}
	vm.Push(result)
	return nil
}

func mapKeyTypeMismatch(key types.Value) MooError {
	return typeMismatchError(key.Type(), types.TYPE_STR, types.TYPE_INT, types.TYPE_OBJ,
		types.TYPE_ERR, types.TYPE_FLOAT, types.TYPE_ANON, types.TYPE_WAIF, types.TYPE_BOOL)
}

func (vm *VM) executeCheckMapLimit() error {
	if errCode := vm.Builtins.CheckMapLimitForTask(vm.Context, vm.Peek(0)); errCode != types.E_NONE {
		return vm.quotaError("map too large")
	}
	return nil
}

func (vm *VM) executeLength() error {
	coll := vm.Pop()

	switch coll.Type() {
	case types.TYPE_LIST:
		vm.Push(types.NewInt(int64(coll.Len())))
	case types.TYPE_STR:
		vm.Push(types.NewInt(int64(coll.StrCharLen())))
	case types.TYPE_MAP:
		vm.Push(types.NewInt(int64(coll.Len())))
	default:
		return newMooErrorf(types.E_TYPE, "cannot get length of %s", coll.Type().String())
	}
	return nil
}

// executeListAppend handles OP_LIST_APPEND: pop elem, pop list; push list with elem appended.
// Used for building lists with splices (non-splice elements).
func (vm *VM) executeListAppend() error {
	elem := vm.Pop()
	listVal := vm.Pop()

	if listVal.Type() != types.TYPE_LIST {
		// Toast OP_LIST_ADD_TAIL: PUSH_TYPE_MISMATCH(1, list.type, TYPE_LIST).
		return typeMismatchError(listVal.Type(), types.TYPE_LIST)
	}

	// Append (COW). list.Append maintains the cached byte-size incrementally so
	// the quota check below stays O(1) instead of re-walking the whole list.
	result := listVal.Append(elem)
	if errCode := vm.Builtins.CheckListLimitForTask(vm.Context, result); errCode != types.E_NONE {
		return vm.quotaError("list too large")
	}

	vm.Push(result)
	return nil
}

// executeListExtend handles OP_LIST_EXTEND: pop src, pop list; push list with all elements of src appended.
// Used for building lists with splices (splice elements -- @list extends the accumulator).
func (vm *VM) executeListExtend() error {
	srcVal := vm.Pop()
	listVal := vm.Pop()

	// Toast OP_LIST_APPEND reports the tail's type before the base's:
	// PUSH_TYPE_MISMATCH(1, tail.type != TYPE_LIST ? tail.type : list.type,
	// TYPE_LIST) (execute.cc).
	if srcVal.Type() != types.TYPE_LIST {
		return typeMismatchError(srcVal.Type(), types.TYPE_LIST)
	}
	if listVal.Type() != types.TYPE_LIST {
		return typeMismatchError(listVal.Type(), types.TYPE_LIST)
	}

	// Concat (COW). list.Concat maintains the cached byte-size incrementally so
	// the quota check below stays O(1) instead of re-walking the whole list.
	result := listVal.Concat(srcVal)
	if errCode := vm.Builtins.CheckListLimitForTask(vm.Context, result); errCode != types.E_NONE {
		return vm.quotaError("list too large")
	}

	vm.Push(result)
	return nil
}

func (vm *VM) executeSplice() error {
	val := vm.Pop()

	// Standalone @expr: operand must be a list, otherwise E_TYPE. Toast
	// OP_CHECK_LIST_FOR_SPLICE: PUSH_TYPE_MISMATCH(1, type, TYPE_LIST), so the
	// value is {{132}, got type code}.
	if val.Type() != types.TYPE_LIST {
		return typeMismatchError(val.Type(), types.TYPE_LIST)
	}

	vm.Push(val)
	return nil
}
