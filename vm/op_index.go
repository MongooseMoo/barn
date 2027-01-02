package vm

import (
	"github.com/MongooseMoo/barn/bytecode"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func (vm *VM) executeIndex() error {
	index := vm.Pop()
	collection := vm.Pop()

	switch collection.Type() {
	case types.TYPE_LIST:
		if index.Type() != types.TYPE_INT {
			return newMooError(types.E_TYPE, "list index must be integer")
		}
		indexVal := index.Int()
		if indexVal < 1 || indexVal > int64(collection.Len()) {
			return newMooError(types.E_RANGE, "list index out of range")
		}
		vm.Push(collection.Get(int(indexVal)))
		return nil

	case types.TYPE_STR:
		if index.Type() != types.TYPE_INT {
			return newMooError(types.E_TYPE, "string index must be integer")
		}
		indexVal := index.Int()
		if indexVal < 1 || indexVal > int64(collection.StrCharLen()) {
			return newMooError(types.E_RANGE, "string index out of range")
		}
		s := collection.Str()
		if collection.StrIsSingleByte() {
			vm.Push(types.NewStr(s[indexVal-1 : indexVal]))
		} else {
			vm.Push(types.NewStr(types.CharSlice(s, int(indexVal-1), int(indexVal))))
		}
		return nil

	case types.TYPE_MAP:
		// Map keys must be scalar types (not list or map)
		switch index.Type() {
		case types.TYPE_LIST, types.TYPE_MAP:
			return newMooError(types.E_TYPE, "invalid map key type")
		}
		val, ok := collection.MapGet(index)
		if !ok || index.IsNaNFloat() {
			return newMooError(types.E_RANGE, "map key not found")
		}
		vm.Push(val)
		return nil

	case types.TYPE_WAIF:
		return vm.startWaifIndexCall(collection, "_index", []types.Value{index})

	default:
		return newMooErrorf(types.E_TYPE, "cannot index %s", collection.Type().String())
	}
}

// executePushRef is Toast's OP_PUSH_REF (execute.cc): a nested assignment
// descends only through lists, maps and WAIFs. Any other collection, a string
// included, raises E_TYPE before the index is checked, so x[i][j] = v on a
// string x is E_TYPE whatever i is.
func (vm *VM) executePushRef() error {
	index, collectionType := vm.Peek(0), vm.Peek(1).Type()
	var mismatch error
	switch collectionType {
	case types.TYPE_LIST:
		if index.Type() != types.TYPE_INT {
			mismatch = typeMismatchError(index.Type(), types.TYPE_INT)
		}
	case types.TYPE_MAP:
		// Only a list or map key is a type mismatch; the none that ^ and $
		// push for an empty map is looked up and not found (E_RANGE).
		if index.Type() == types.TYPE_LIST || index.Type() == types.TYPE_MAP {
			mismatch = mapKeyTypeMismatch(index)
		}
	case types.TYPE_WAIF:
		// The index handler validates its own argument.
	default:
		mismatch = typeMismatchError(collectionType, types.TYPE_LIST, types.TYPE_MAP, types.TYPE_WAIF)
	}
	if mismatch != nil {
		vm.Pop() // index
		vm.Pop() // collection
		return mismatch
	}
	return vm.executeIndex()
}

func (vm *VM) executeIndexSet(mapLiteral bool) error {
	// Bytecode: OP_INDEX_SET <varIdx:byte>
	// Stack: [... value_copy index] (value_copy and index on top)
	// After: modifies collection in locals[varIdx], pops index and value_copy
	varIdx := vm.fetchLocal()
	index := vm.Pop()
	value := vm.Pop()

	// Read the collection from the variable slot
	coll := vm.CurrentFrame().Locals[varIdx]
	if coll.Type() == types.TYPE_WAIF {
		if err := vm.startWaifIndexCall(coll, "_set_index", []types.Value{index, value}); err != nil {
			return err
		}
		vm.CurrentFrame().DiscardReturn = true
		vm.CurrentFrame().ReturnLocal = varIdx + 1
		return nil
	}

	// Perform the index assignment using the shared setAtIndex helper
	newColl, errCode := setAtIndex(vm.Builtins, vm.Context, coll, index, value)
	if errCode != types.E_NONE {
		// Map error codes to error strings for the VM error handler
		switch errCode {
		case types.E_TYPE:
			// Only literal insertion carries a zero-tick prefix; Toast
			// reports the allowed key types for MAP_INSERT, not INDEXSET.
			if mapLiteral && coll.Type() == types.TYPE_MAP && !types.IsValidMapKey(index) {
				return mapKeyTypeMismatch(index)
			}
			return newMooError(types.E_TYPE, "invalid index assignment")
		case types.E_RANGE:
			return newMooError(types.E_RANGE, "index out of range")
		case types.E_INVARG:
			return newMooError(types.E_INVARG, "invalid argument for index assignment")
		case types.E_QUOTA:
			return vm.quotaError("value too large")
		default:
			return newMooError(errCode, "index assignment error")
		}
	}

	// Write the modified collection back to the variable slot
	vm.releaseLocal(coll)
	vm.CurrentFrame().setLocal(varIdx, newColl)

	return nil
}

func (vm *VM) startWaifIndexCall(collection types.Value, name string, args []types.Value) error {
	if vm.Store == nil {
		return newMooError(types.E_INVIND, "invalid waif class")
	}
	classID, errCode := vm.Context.StoreTxn.WaifClass(collection)
	if errCode != types.E_NONE || !validForRead(vm.Context.StoreTxn, classID) {
		return newMooError(types.E_INVIND, "invalid waif class")
	}
	owner, errCode := vm.Context.StoreTxn.ObjectOwner(classID)
	if errCode != types.E_NONE {
		return newMooError(errCode, "invalid waif class")
	}
	ownerIsWizard, _ := hasObjectFlagForRead(vm.Context.StoreTxn, owner, dbstore.FlagWizard)
	if !ownerIsWizard {
		return newMooError(types.E_TYPE, "waif class owner is not a wizard")
	}
	err := vm.startVerbCall(collection, name, args)
	if err != nil && errorCode(err) == types.E_VERBNF {
		return newMooError(types.E_TYPE, "waif has no index handler")
	}
	return err
}

// fastRangeSetIntPair applies a pair literal to a local range when its
// assignment value is immediately discarded. The normal instructions handle
// checkpoints, errors, and any program that uses the assignment value.
func (vm *VM) fastRangeSetIntPair(frame *StackFrame, code []byte, ip int, first, second types.Value) int {
	// Following DUP: load the bounds, charge the store tick, assign, and pop.
	if len(code)-ip < 10 ||
		bytecode.OpCode(code[ip+1]) != bytecode.OP_GET_VAR ||
		bytecode.OpCode(code[ip+3]) != bytecode.OP_GET_VAR ||
		bytecode.OpCode(code[ip+5]) != bytecode.OP_TICKS || code[ip+6] != 1 ||
		bytecode.OpCode(code[ip+7]) != bytecode.OP_RANGE_SET ||
		bytecode.OpCode(code[ip+9]) != bytecode.OP_POP ||
		!first.IsInt() || !second.IsInt() {
		return 0
	}
	slot := code[ip+8]
	base := frame.Locals[slot]
	start, end := frame.Locals[code[ip+2]], frame.Locals[code[ip+4]]
	if base.Type() != types.TYPE_LIST || !start.IsInt() || !end.IsInt() {
		return 0
	}
	if base.MayHoldFinalizable() {
		return 0 // The full opcode checks WAIF sizes in the current snapshot.
	}
	length := base.Len()
	if start.Int() > int64(length)+1 || end.Int() < 0 {
		return 0
	}
	prefix := int(max(start.Int(), 1) - 1)
	suffix := listRangeSuffixOffset(end.Int(), length)
	if prefix == 0 && suffix == length {
		return 0
	}
	limit := vm.Builtins.ListValueLimitForTask(vm.Context)
	if limit > 0 && types.ListBytes([]types.Value{first, second}) > limit {
		return 0
	}
	if !vm.fastTick() {
		return 0
	}
	result := base.ReplaceListRangeWithIntPair(prefix, suffix, first.Int(), second.Int())
	if limit > 0 && result.ByteSize() > limit {
		vm.Ticks--
		return 0
	}
	vm.releaseLocal(base)
	frame.setLocal(int(slot), result)
	vm.SP--
	return 10
}

func (vm *VM) executeRangeSet() error {
	// Bytecode: OP_RANGE_SET <varIdx:byte>
	// Stack: [... value_copy start end] (end on top)
	// After: modifies collection in locals[varIdx], pops end, start, and value_copy
	varIdx := vm.fetchLocal()
	end := vm.Pop()
	start := vm.Pop()
	value := vm.Pop()

	// Read the collection from the variable slot
	coll := vm.CurrentFrame().Locals[varIdx]

	// Perform range assignment based on collection type
	if value.Type() != coll.Type() {
		return typeMismatchError(value.Type(), coll.Type())
	}
	if coll.Type() == types.TYPE_LIST || coll.Type() == types.TYPE_STR {
		if end.Type() != types.TYPE_INT {
			return typeMismatchError(end.Type(), types.TYPE_INT)
		}
		if start.Type() != types.TYPE_INT {
			return typeMismatchError(start.Type(), types.TYPE_INT)
		}
	}
	var newColl types.Value
	switch coll.Type() {
	case types.TYPE_LIST:
		startIdx := start.Int()
		endIdx := end.Int()

		length := coll.Len()

		if err := checkRangeSetBounds(startIdx, endIdx, int64(length), "list"); err != nil {
			return err
		}

		prefixLen := int(max(startIdx, 1) - 1)
		newColl = coll.ReplaceListRange(prefixLen, listRangeSuffixOffset(endIdx, length), value)

	case types.TYPE_STR:
		startIdx := start.Int()
		endIdx := end.Int()

		strLen := int64(coll.StrCharLen())

		if err := checkRangeSetBounds(startIdx, endIdx, strLen, "string"); err != nil {
			return err
		}

		// Clamp both cuts into the string: a start below 1 keeps no prefix
		// and an end past the length keeps no suffix. Compare before
		// subtracting so a start of math.MinInt64 cannot wrap to MaxInt64.
		prefixEnd := 0
		if startIdx > 1 {
			prefixEnd = int(startIdx - 1)
		}
		suffixStart := int(min(endIdx, strLen))

		var code types.ErrorCode
		newColl, code = spliceString(vm.Builtins, vm.Context, coll, value, int(strLen), prefixEnd, suffixStart)
		if code != types.E_NONE {
			return vm.quotaError("string too long")
		}

	case types.TYPE_MAP:
		// Toast execute.cc EOP_RANGESET: the value type, then the bound
		// types, then the keys. There is no from > to check.
		newMap := value
		if err := mapRangeBoundMismatch(start, end); err != nil {
			return err
		}
		startIdx := coll.KeyPosition(start)
		if startIdx == 0 {
			return newMooError(types.E_RANGE, "map range start key not found")
		}
		endIdx := coll.KeyPosition(end)
		if endIdx == 0 {
			return newMooError(types.E_RANGE, "map range end key not found")
		}
		length := coll.Len()
		prefix := int(startIdx) - 1
		result := make([][2]types.Value, 0, prefix+newMap.Len()+length-int(endIdx))
		result = coll.AppendMapPairs(result, 1, prefix)
		result = newMap.AppendMapPairs(result, 1, newMap.Len())
		result = coll.AppendMapPairs(result, int(endIdx)+1, length)
		newColl = types.NewMap(result)

	default:
		return typeMismatchError(coll.Type(), types.TYPE_LIST, types.TYPE_MAP, types.TYPE_STR)
	}

	// Check size limits on the result
	switch newColl.Type() {
	case types.TYPE_LIST:
		if errCode := vm.Builtins.CheckListLimitForTask(vm.Context, newColl); errCode != types.E_NONE {
			return vm.quotaError("list too large")
		}
	case types.TYPE_MAP:
		if errCode := vm.Builtins.CheckMapLimitForTask(vm.Context, newColl); errCode != types.E_NONE {
			return vm.quotaError("map too large")
		}
	}

	// Write modified collection back to variable slot
	vm.releaseLocal(coll)
	vm.CurrentFrame().setLocal(varIdx, newColl)

	return nil
}

// checkRangeSetBounds applies Toast's list and string range-assignment
// bounds (execute.cc EOP_RANGESET): E_RANGE only when start > length + 1 or
// end < 0. A start below 1 and an end past the length are both accepted.
func checkRangeSetBounds(startIdx, endIdx, length int64, kind string) error {
	if startIdx > length+1 {
		return newMooError(types.E_RANGE, kind+" range start out of bounds")
	}
	if endIdx < 0 {
		return newMooError(types.E_RANGE, kind+" range end out of bounds")
	}
	return nil
}

// listRangeSuffixOffset is the zero-based start of the suffix to copy.
// Clamp in the index's original width before converting to a slice offset.
func listRangeSuffixOffset(end int64, length int) int {
	return int(min(max(end, 0), int64(length)))
}

func (vm *VM) executeRange() error {
	end := vm.Pop()
	start := vm.Pop()
	collection := vm.Pop()

	if collection.Type() == types.TYPE_LIST || collection.Type() == types.TYPE_STR {
		if end.Type() != types.TYPE_INT {
			return typeMismatchError(end.Type(), types.TYPE_INT)
		}
		if start.Type() != types.TYPE_INT {
			return typeMismatchError(start.Type(), types.TYPE_INT)
		}
	}
	switch collection.Type() {
	case types.TYPE_LIST:
		startIdx := start.Int()
		endIdx := end.Int()
		length := int64(collection.Len())

		if startIdx > endIdx {
			vm.Push(types.NewEmptyList())
			return nil
		}
		if startIdx < 1 || startIdx > length {
			return newMooError(types.E_RANGE, "list range start out of range")
		}
		if endIdx < 1 || endIdx > length {
			return newMooError(types.E_RANGE, "list range end out of range")
		}

		vm.Push(collection.SliceWithMemo(int(startIdx), int(endIdx), &vm.listSliceMemo))
		return nil

	case types.TYPE_STR:
		startIdx := start.Int()
		endIdx := end.Int()
		length := int64(collection.StrCharLen())

		if startIdx > endIdx {
			vm.Push(types.NewStr(""))
			return nil
		}
		if startIdx < 1 || startIdx > length {
			return newMooError(types.E_RANGE, "string range start out of range")
		}
		if endIdx < 1 || endIdx > length {
			return newMooError(types.E_RANGE, "string range end out of range")
		}

		vm.Push(collection.StrSlice(int(startIdx-1), int(endIdx)))
		return nil

	case types.TYPE_MAP:
		// Toast execute.cc OP_RANGE_REF: the bound types, then compare()
		// on the bounds. from sorting after to gives [] whatever the keys;
		// otherwise a missing key raises E_RANGE. compare() puts any float
		// after a NaN and a NaN after any float.
		if err := mapRangeBoundMismatch(start, end); err != nil {
			return err
		}
		unordered := start.Type() == types.TYPE_FLOAT && end.Type() == types.TYPE_FLOAT && (start.IsNaN() || end.IsNaN())
		if unordered || types.CompareMapKeys(start, end) > 0 {
			vm.Push(types.NewEmptyMap())
			return nil
		}
		startIdx := collection.KeyPosition(start)
		if startIdx == 0 {
			return newMooError(types.E_RANGE, "map range start key not found")
		}
		endIdx := collection.KeyPosition(end)
		if endIdx == 0 {
			return newMooError(types.E_RANGE, "map range end key not found")
		}

		vm.Push(collection.MapRangeByPosition(int(startIdx), int(endIdx)))
		return nil

	default:
		return typeMismatchError(collection.Type(), types.TYPE_LIST, types.TYPE_MAP, types.TYPE_STR)
	}
}

// mapRangeBoundMismatch is Toast's bound check for a map range read or
// assignment (execute.cc OP_RANGE_REF and EOP_RANGESET): only a list or map
// bound is rejected, so the none that ^ and $ push for an empty map passes on
// to the key lookup. The error names the upper bound when it is a collection,
// an anonymous object included, and the lower bound otherwise.
func mapRangeBoundMismatch(start, end types.Value) error {
	listOrMap := func(v types.Value) bool { return v.Type() == types.TYPE_LIST || v.Type() == types.TYPE_MAP }
	if !listOrMap(start) && !listOrMap(end) {
		return nil
	}
	switch end.Type() {
	case types.TYPE_LIST, types.TYPE_MAP, types.TYPE_ANON:
		return mapKeyTypeMismatch(end)
	}
	return mapKeyTypeMismatch(start)
}

// firstIndex is ^ for a string or list: 1, or 0 when it is empty, as Toast's
// EOP_FIRST pushes. On an empty value ""[^..$] is then [0..0], which raises
// E_RANGE.
func firstIndex(coll types.Value) int64 {
	if coll.Len() > 0 {
		return 1
	}
	return 0
}

// executeIndexMarker resolves ^/$ markers against a collection. Map markers
// expose keys in both index and range expressions.
func (vm *VM) executeIndexMarker() error {
	marker := vm.FetchByte()
	coll := vm.Pop()
	if coll.Type() == types.TYPE_MAP {
		switch marker {
		case bytecode.RangeMarkerFirst:
			marker = bytecode.IndexMarkerFirst
		case bytecode.RangeMarkerLast:
			marker = bytecode.IndexMarkerLast
		}
	}
	if marker == bytecode.RangeMarkerFirst || marker == bytecode.RangeMarkerLast {
		if coll.Type() != types.TYPE_LIST && coll.Type() != types.TYPE_STR && coll.Type() != types.TYPE_MAP {
			return typeMismatchError(coll.Type(), types.TYPE_STR, types.TYPE_LIST, types.TYPE_MAP)
		}
		if marker == bytecode.RangeMarkerFirst {
			vm.Push(types.NewInt(firstIndex(coll)))
		} else if coll.Type() == types.TYPE_STR {
			vm.Push(types.NewInt(int64(coll.StrCharLen())))
		} else {
			vm.Push(types.NewInt(int64(coll.Len())))
		}
		return nil
	}

	switch coll.Type() {
	case types.TYPE_LIST:
		switch marker {
		case bytecode.IndexMarkerFirst:
			vm.Push(types.NewInt(firstIndex(coll)))
		case bytecode.IndexMarkerLast:
			vm.Push(types.NewInt(int64(coll.Len())))
		default:
			return newMooError(types.E_INVARG, "invalid index marker")
		}
		return nil

	case types.TYPE_STR:
		switch marker {
		case bytecode.IndexMarkerFirst:
			vm.Push(types.NewInt(firstIndex(coll)))
		case bytecode.IndexMarkerLast:
			vm.Push(types.NewInt(int64(coll.StrCharLen())))
		default:
			return newMooError(types.E_INVARG, "invalid index marker")
		}
		return nil

	case types.TYPE_MAP:
		if marker != bytecode.IndexMarkerFirst && marker != bytecode.IndexMarkerLast {
			return newMooError(types.E_INVARG, "invalid index marker")
		}
		key, ok := coll.MapBoundaryKey(marker == bytecode.IndexMarkerLast)
		if !ok {
			// Toast's EOP_FIRST/EOP_LAST push var_ref(none) when mapfirst or
			// maplast finds no entry (execute.cc), as an index and as a range
			// bound: a TYPE_NONE value, the type of an unassigned local.
			// Indexing the empty map with it raises E_RANGE; assigning it
			// leaves the variable unbound; a range orders it by type code.
			key = types.Unbound
		}
		vm.Push(key)
		return nil

	default:
		return typeMismatchError(coll.Type(), types.TYPE_STR, types.TYPE_LIST, types.TYPE_MAP)
	}
}

// executeListRange handles OP_LIST_RANGE: pop end, start; push {start..end} list.
// MOO ranges ascend if start <= end and descend if start > end.
// Accepts INT and OBJ types (OBJ treated as its ID value).
func (vm *VM) executeListRange() error {
	endVal := vm.Pop()
	startVal := vm.Pop()

	// Extract integer values; object IDs are accepted as integer-like indices.
	var start, end int64

	switch startVal.Type() {
	case types.TYPE_INT:
		start = startVal.Int()
	case types.TYPE_OBJ, types.TYPE_ANON:
		start = int64(startVal.ID())
	default:
		return newMooError(types.E_TYPE, "list range requires integer start")
	}

	switch endVal.Type() {
	case types.TYPE_INT:
		end = endVal.Int()
	case types.TYPE_OBJ, types.TYPE_ANON:
		end = int64(endVal.ID())
	default:
		return newMooError(types.E_TYPE, "list range requires integer end")
	}

	// Unsigned subtraction preserves the distance even across the signed bounds.
	distance := uint64(end) - uint64(start)
	step := int64(1)
	if start > end {
		distance = uint64(start) - uint64(end)
		step = -1
	}
	// Bound the allocation before constructing the list. Like ordinary lists,
	// a range whose byte size exactly reaches the configured quota fits.
	overhead := types.ValueBytes(types.NewList(nil))
	itemBytes := types.ValueBytes(types.NewInt(0))
	maxItems := uint64((int(^uint(0)>>1) - overhead) / itemBytes)
	if vm.Builtins != nil {
		if limit := vm.Builtins.ListValueLimitForTask(vm.Context); limit > 0 {
			if limit < overhead || distance >= uint64((limit-overhead)/itemBytes) {
				return vm.quotaError("list too large")
			}
		}
	}
	if distance >= maxItems {
		return newMooError(types.E_QUOTA, "list too large")
	}
	elements := make([]types.Value, int(distance)+1)
	value := start
	for i := range elements {
		elements[i] = types.NewInt(value)
		if i+1 < len(elements) {
			value += step
		}
	}

	vm.Push(types.NewList(elements))
	return nil
}
