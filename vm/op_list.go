package vm

import (
	"encoding/binary"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/types"
)

// fastListPair consumes MAKE_LIST 1, a tick-free local or constant load, and
// LIST_APPEND without allocating the singleton prefix. The encoded instructions
// are still used at tick checkpoints, under coverage, and on errors.
func (vm *VM) fastListPair(frame *StackFrame, code []byte, ip int) int {
	if len(code)-ip < 4 || code[ip+1] != 1 || vm.SP == 0 {
		return 0
	}
	second, next := passiveListTail(frame, code, ip+2)
	if next == 0 {
		return 0
	}
	first := vm.Stack[vm.SP-1]
	if !vm.fastTick() {
		return 0
	}
	if next < len(code) && bytecode.OpCode(code[next]) == bytecode.OP_DUP {
		if width := vm.fastRangeSetIntPair(frame, code, next, first, second); width != 0 {
			return next - ip + width
		}
	}
	var list types.Value
	if third, end := passiveListTail(frame, code, next); end != 0 {
		list, next = passiveListLiteral(frame, code, end, first, second, third)
	} else {
		list = types.NewList2(first, second)
	}
	if vm.Builtins.CheckListLimitForTask(vm.Context, list) != types.E_NONE {
		vm.Ticks--
		return 0
	}
	// Each append adds a positive byte size. If this prefix fits, so did
	// each of its earlier appends. Nonpassive and unbound loads stay native.
	vm.Stack[vm.SP-1] = list
	return next - ip
}

func passiveListLiteral(frame *StackFrame, code []byte, next int, first, second, third types.Value) (types.Value, int) {
	storage := [6]types.Value{first, second, third}
	values := storage[:3]
	for {
		value, end := passiveListTail(frame, code, next)
		if end == 0 {
			return types.NewSmallList(values), next
		}
		if len(values) == len(storage) {
			return longPassiveListLiteral(frame, code, end, values, value)
		}
		values = append(values, value)
		next = end
	}
}

func longPassiveListLiteral(frame *StackFrame, code []byte, next int, prefix []types.Value, last types.Value) (types.Value, int) {
	values := make([]types.Value, len(prefix)+1, len(prefix)*2)
	copy(values, prefix)
	values[len(prefix)] = last
	for {
		value, end := passiveListTail(frame, code, next)
		if end == 0 {
			return types.NewList(values), next
		}
		values = append(values, value)
		next = end
	}
}

func passiveListTail(frame *StackFrame, code []byte, at int) (types.Value, int) {
	if at >= len(code) {
		return types.None, 0
	}
	op := bytecode.OpCode(code[at])
	width := 2
	switch {
	case bytecode.IsImmediateInt(op):
		width = 1
	case op == bytecode.OP_PUSH_INT:
		width = 9
	case op == bytecode.OP_PUSH_WIDE:
		width = 3
	case op == bytecode.OP_PUSH || op == bytecode.OP_GET_VAR:
	default:
		return types.None, 0
	}
	end := at + width
	if end >= len(code) || code[end] != byte(bytecode.OP_LIST_APPEND) {
		return types.None, 0
	}
	switch op {
	case bytecode.OP_GET_VAR:
		value := frame.Locals[code[at+1]]
		if value.IsUnbound() {
			return types.None, 0
		}
		return value, end + 1
	case bytecode.OP_PUSH:
		return frame.Program.Constants[code[at+1]], end + 1
	case bytecode.OP_PUSH_WIDE:
		return frame.Program.Constants[binary.BigEndian.Uint16(code[at+1:end])], end + 1
	case bytecode.OP_PUSH_INT:
		return types.NewInt(int64(binary.BigEndian.Uint64(code[at+1 : end]))), end + 1
	}
	return types.NewInt(int64(bytecode.GetImmediateValue(op))), end + 1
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
	var result types.Value
	if count == 2 {
		second := vm.Pop()
		result = types.NewList2(vm.Pop(), second)
	} else {
		result = types.NewList(vm.PopN(int(count)))
	}
	if errCode := vm.Builtins.CheckListLimitForTask(vm.Context, result); errCode != types.E_NONE {
		return vm.quotaError("list too large")
	}
	vm.Push(result)
	return nil
}

func (vm *VM) executeMakeMap() error {
	count := int(vm.FetchByte())
	result := types.NewEmptyMap()
	if count != 0 {
		var err error
		result, err = vm.popMapPairs(count)
		if err != nil {
			return err
		}
	}
	if errCode := vm.Builtins.CheckMapLimitForTask(vm.Context, result); errCode != types.E_NONE {
		return vm.quotaError("map too large")
	}
	vm.Push(result)
	return nil
}

func (vm *VM) popMapPairs(count int) (types.Value, error) {
	var small [16][2]types.Value
	var pairs [][2]types.Value
	if count <= len(small) {
		pairs = small[:count]
	} else {
		pairs = make([][2]types.Value, count)
	}
	var mismatch error

	for i := count - 1; i >= 0; i-- {
		val := vm.Pop()
		key := vm.Pop()
		if mismatch == nil && !types.IsValidMapKey(key) {
			mismatch = mapKeyTypeMismatch(key)
		}
		pairs[i] = [2]types.Value{key, val}
	}
	if mismatch != nil {
		return types.None, mismatch
	}
	return types.NewMap(pairs), nil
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
	if errCode := vm.Builtins.CheckEditLimitForTask(vm.Context, listVal, result, types.None, elem); errCode != types.E_NONE {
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
