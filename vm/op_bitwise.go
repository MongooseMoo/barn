package vm

import (
	"github.com/MongooseMoo/barn/types"
)

// Bitwise operations

// bitwiseTypeMismatch is Toast's PUSH_TYPE_MISMATCH(1, lhs_type != TYPE_INT ?
// lhs_type : rhs_type, TYPE_INT) for the binary bitwise and shift operators.
func bitwiseTypeMismatch(a, b types.Value) error {
	got := a.Type()
	if got == types.TYPE_INT {
		got = b.Type()
	}
	return typeMismatchError(got, types.TYPE_INT)
}

func (vm *VM) executeBitOr() error {
	b := vm.Pop()
	a := vm.Pop()

	if a.Type() != types.TYPE_INT || b.Type() != types.TYPE_INT {
		return bitwiseTypeMismatch(a, b)
	}

	vm.Push(types.NewInt(a.Int() | b.Int()))
	return nil
}

func (vm *VM) executeBitAnd() error {
	b := vm.Pop()
	a := vm.Pop()

	if a.Type() != types.TYPE_INT || b.Type() != types.TYPE_INT {
		return bitwiseTypeMismatch(a, b)
	}

	vm.Push(types.NewInt(a.Int() & b.Int()))
	return nil
}

func (vm *VM) executeBitXor() error {
	b := vm.Pop()
	a := vm.Pop()

	if a.Type() != types.TYPE_INT || b.Type() != types.TYPE_INT {
		return bitwiseTypeMismatch(a, b)
	}

	vm.Push(types.NewInt(a.Int() ^ b.Int()))
	return nil
}

func (vm *VM) executeBitNot() error {
	a := vm.Pop()

	if a.Type() != types.TYPE_INT {
		return typeMismatchError(a.Type(), types.TYPE_INT)
	}

	vm.Push(types.NewInt(^a.Int()))
	return nil
}

func (vm *VM) executeShl() error {
	b := vm.Pop()
	a := vm.Pop()

	if a.Type() != types.TYPE_INT || b.Type() != types.TYPE_INT {
		return bitwiseTypeMismatch(a, b)
	}
	bVal := b.Int()

	if bVal < 0 {
		return newMooError(types.E_INVARG, "negative shift count")
	}
	if bVal == 64 {
		vm.Push(types.NewInt(0))
		return nil
	}
	if bVal > 64 {
		return newMooError(types.E_INVARG, "invalid shift count")
	}

	vm.Push(types.NewInt(a.Int() << uint(bVal)))
	return nil
}

func (vm *VM) executeShr() error {
	b := vm.Pop()
	a := vm.Pop()

	if a.Type() != types.TYPE_INT || b.Type() != types.TYPE_INT {
		return bitwiseTypeMismatch(a, b)
	}
	bVal := b.Int()

	if bVal < 0 {
		return newMooError(types.E_INVARG, "negative shift count")
	}
	if bVal == 64 {
		vm.Push(types.NewInt(0))
		return nil
	}
	if bVal > 64 {
		return newMooError(types.E_INVARG, "invalid shift count")
	}

	// Use unsigned cast for logical right shift (zero-fill, not sign-extending)
	result := int64(uint64(a.Int()) >> uint(bVal))
	vm.Push(types.NewInt(result))
	return nil
}
