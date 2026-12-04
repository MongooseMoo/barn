package vm

import (
	"github.com/MongooseMoo/barn/types"
)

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
			return mapLiteralKeyTypeError(key)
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

func mapLiteralKeyTypeError(key types.Value) MooError {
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
