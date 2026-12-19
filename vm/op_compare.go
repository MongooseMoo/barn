package vm

import (
	"strings"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/types"
)

// Comparison operations

func (vm *VM) executeEq() error {
	b := vm.Pop()
	a := vm.Pop()
	if vm.valuesEqual(a, b) {
		vm.Push(types.NewInt(1))
	} else {
		vm.Push(types.NewInt(0))
	}
	return nil
}

func (vm *VM) executeNe() error {
	b := vm.Pop()
	a := vm.Pop()
	if !vm.valuesEqual(a, b) {
		vm.Push(types.NewInt(1))
	} else {
		vm.Push(types.NewInt(0))
	}
	return nil
}

func (vm *VM) executeLt() error {
	b := vm.Pop()
	a := vm.Pop()

	// Type-specific comparison
	result, err := compareValues(a, b, vm.promoting())
	if err != nil {
		return err
	}

	if result < 0 {
		vm.Push(types.NewInt(1))
	} else {
		vm.Push(types.NewInt(0))
	}
	return nil
}

func (vm *VM) executeLe() error {
	b := vm.Pop()
	a := vm.Pop()

	result, err := compareValues(a, b, vm.promoting())
	if err != nil {
		return err
	}

	if result <= 0 {
		vm.Push(types.NewInt(1))
	} else {
		vm.Push(types.NewInt(0))
	}
	return nil
}

func (vm *VM) executeGt() error {
	b := vm.Pop()
	a := vm.Pop()

	result, err := compareValues(a, b, vm.promoting())
	if err != nil {
		return err
	}

	if result > 0 {
		vm.Push(types.NewInt(1))
	} else {
		vm.Push(types.NewInt(0))
	}
	return nil
}

func (vm *VM) executeGe() error {
	b := vm.Pop()
	a := vm.Pop()

	result, err := compareValues(a, b, vm.promoting())
	if err != nil {
		return err
	}

	if result >= 0 {
		vm.Push(types.NewInt(1))
	} else {
		vm.Push(types.NewInt(0))
	}
	return nil
}

// listIndex is Toast's ismember(element, list, 0) for a list: the one-based
// position of the first case-insensitively equal element, or 0.
func (vm *VM) listIndex(element, list types.Value) int {
	items := list.Elements()
	switch element.Type() {
	case types.TYPE_INT:
		// Only 0 and 1 can match a boolean. Other integers can stay
		// in the strict path when float promotion is disabled.
		needle := element.Int()
		if !vm.promoting() && needle != 0 && needle != 1 {
			for i, item := range items {
				if item.Type() == types.TYPE_INT && item.Int() == needle {
					return i + 1
				}
			}
			return 0
		}
	case types.TYPE_FLOAT, types.TYPE_BOOL:
		// These types can participate in mixed-type equality below.
	default:
		if element.Type() == types.TYPE_STR {
			return list.ListIndexOfString(element.Str(), false)
		}
	}
	for i, item := range items {
		if vm.valuesEqual(element, item) {
			return i + 1
		}
	}
	return 0
}

func (vm *VM) executeIn() error {
	collection := vm.Pop()
	element := vm.Pop()

	// Check if element is in collection
	switch collection.Type() {
	case types.TYPE_LIST:
		vm.Push(types.NewInt(int64(vm.listIndex(element, collection))))
		return nil

	case types.TYPE_STR:
		if element.Type() == types.TYPE_STR {
			vm.Push(types.NewInt(builtins.StringIndex(collection, element, false, 0)))
			return nil
		}

	case types.TYPE_MAP:
		// For maps, `in` searches the map's VALUES (not keys) and returns the
		// 1-based position of the first matching pair in key-sorted order, or 0.
		// This matches ToastStunt exactly: OP_IN (execute.cc:1403) calls
		// ismember(lhs, rhs, 0); the map branch (collection.cc:46-69) walks the
		// key-sorted rbtree via mapforeach (map.cc:809) and compares the iterated
		// *value* against lhs (do_map_iteration, collection.cc:36). case_matters=0
		// → case-insensitive, hence .Equal here. Do NOT change this to search
		// keys: conformance map.yaml is_member("FOO",["FOO"->"BAR"]) == 0 proves
		// keys are not searched. (Review finding F27 mis-claimed key search.)
		pairs := func(yield func(int, [2]types.Value) bool) {
			i := 0
			collection.VisitMapPairs(func(key, value types.Value) bool {
				next := yield(i, [2]types.Value{key, value})
				i++
				return next
			})
		}
		for i, pair := range pairs {
			if vm.valuesEqual(pair[1], element) {
				vm.Push(types.NewInt(int64(i + 1)))
				return nil
			}
		}
		vm.Push(types.NewInt(0))
		return nil

	}
	return typeMismatchError(collection.Type(), types.TYPE_LIST, types.TYPE_MAP)
}

// valuesEqual is MOO == (Toast equality() with case_matters 0). Under
// PROMOTE_NUMBERS a mixed int/float pair compares as doubles at any depth
// (types.PromotedEqual).
func (vm *VM) valuesEqual(a, b types.Value) bool {
	if vm.promoting() {
		return types.PromotedEqual(a, b, types.Value.Equal)
	}
	return a.Equal(b)
}

// Helper function to compare values. When promote is true (PROMOTE_NUMBERS),
// mixed int/float operands are compared as doubles instead of raising E_TYPE.
func compareValues(a, b types.Value, promote bool) (int, error) {
	// Integer comparison
	aIsInt := a.Type() == types.TYPE_INT
	bIsInt := b.Type() == types.TYPE_INT

	if aIsInt && bIsInt {
		if a.Int() < b.Int() {
			return -1, nil
		} else if a.Int() > b.Int() {
			return 1, nil
		}
		return 0, nil
	}

	// Float comparison
	aIsFloat := a.Type() == types.TYPE_FLOAT
	bIsFloat := b.Type() == types.TYPE_FLOAT

	if aIsFloat && bIsFloat {
		if a.Float() < b.Float() {
			return -1, nil
		} else if a.Float() > b.Float() {
			return 1, nil
		}
		return 0, nil
	}

	if (aIsInt && bIsFloat) || (aIsFloat && bIsInt) {
		// PROMOTE_NUMBERS: compare mixed int/float as doubles (compare_numbers).
		if promote {
			af, _ := numericToFloat(a)
			bf, _ := numericToFloat(b)
			if af < bf {
				return -1, nil
			} else if af > bf {
				return 1, nil
			}
			return 0, nil
		}
		return 0, newMooErrorf(types.E_TYPE, "cannot compare %s and %s", a.Type().String(), b.Type().String())
	}

	// String comparison
	aIsStr := a.Type() == types.TYPE_STR
	bIsStr := b.Type() == types.TYPE_STR

	if aIsStr && bIsStr {
		return compareStringOrder(a.Str(), b.Str()), nil
	}

	// Object comparison (by ID)
	aIsObj := a.Type() == types.TYPE_OBJ
	bIsObj := b.Type() == types.TYPE_OBJ

	if aIsObj && bIsObj {
		if a.ID() < b.ID() {
			return -1, nil
		} else if a.ID() > b.ID() {
			return 1, nil
		}
		return 0, nil
	}

	// Anonymous objects have distinct identity equality, but Toast treats all
	// ANON values as equal for relational ordering.
	if a.Type() == types.TYPE_ANON && b.Type() == types.TYPE_ANON {
		return 0, nil
	}

	// Toast treats all waif values as equal for relational ordering. Identity
	// equality remains reference-based in Value.Equal.
	if a.Type() == types.TYPE_WAIF && b.Type() == types.TYPE_WAIF {
		return 0, nil
	}

	// Toast treats all boolean values as equal for relational ordering.
	if a.Type() == types.TYPE_BOOL && b.Type() == types.TYPE_BOOL {
		return 0, nil
	}

	// Error comparison (by integer code). MOO's relational operators order error
	// values by their numeric code (E_NONE=0, E_TYPE=1, ...), matching ToastStunt.
	aIsErr := a.Type() == types.TYPE_ERR
	bIsErr := b.Type() == types.TYPE_ERR

	if aIsErr && bIsErr {
		if a.Code() < b.Code() {
			return -1, nil
		} else if a.Code() > b.Code() {
			return 1, nil
		}
		return 0, nil
	}

	return 0, typeMismatchError(b.Type(), a.Type())
}

// compareStringOrder compares the lowercased spellings. A difference in the
// ASCII prefix determines the result without copying either operand.
func compareStringOrder(a, b string) int {
	n := min(len(a), len(b))
	for i := range n {
		left, right := a[i], b[i]
		if left|right >= 0x80 {
			// Retain Unicode lowercasing and its treatment of invalid UTF-8.
			return strings.Compare(strings.ToLower(a[i:]), strings.ToLower(b[i:]))
		}
		if left == right {
			continue
		}
		if left >= 'A' && left <= 'Z' {
			left += 'a' - 'A'
		}
		if right >= 'A' && right <= 'Z' {
			right += 'a' - 'A'
		}
		if left < right {
			return -1
		}
		if left > right {
			return 1
		}
	}
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	return 0
}
