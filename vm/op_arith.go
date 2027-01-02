package vm

import (
	"math"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/types"
)

// Arithmetic operations

// promoting reports whether PROMOTE_NUMBERS is enabled for the current task.
func (vm *VM) promoting() bool {
	return vm.Context != nil && vm.Context.RuntimeOptions.PromoteNumbers
}

// promoteNumericPair returns the float64 values of a and b when each is numeric
// (int or float). It is only consulted on the slow path after the strict
// same-type fast paths have already been tried, so it never affects the hot
// int+int / float+float branches. The bothNumeric return is false when either
// operand is not a number, in which case the caller falls through to E_TYPE.
func promoteNumericPair(a, b types.Value) (af, bf float64, bothNumeric bool) {
	af, aok := numericToFloat(a)
	bf, bok := numericToFloat(b)
	return af, bf, aok && bok
}

// numericToFloat converts an int or float Value to float64.
func numericToFloat(v types.Value) (float64, bool) {
	switch v.Type() {
	case types.TYPE_INT:
		return float64(v.Int()), true
	case types.TYPE_FLOAT:
		return v.Float(), true
	}
	return 0, false
}

func (vm *VM) executeAdd() error {
	b := vm.Pop()
	a := vm.Pop()

	// Fast path: numeric addition is by far the most common case in hot loops,
	// so test it before string/list to avoid failed type assertions per op.
	if a.Type() == types.TYPE_INT {
		if b.Type() == types.TYPE_INT {
			vm.Push(types.NewInt(a.Int() + b.Int()))
			return nil
		}
	}
	if a.Type() == types.TYPE_FLOAT {
		if b.Type() == types.TYPE_FLOAT {
			result := a.Float() + b.Float()
			if math.IsNaN(result) || math.IsInf(result, 0) {
				return newMooError(types.E_FLOAT, "result is NaN or Inf")
			}
			vm.Push(types.NewFloat(result))
			return nil
		}
	}

	// Handle string concatenation
	if a.Type() == types.TYPE_STR {
		if b.Type() == types.TYPE_STR {
			if errCode := vm.Builtins.CheckStringLengthForTask(vm.Context, a.Len()+b.Len()); errCode != types.E_NONE {
				return vm.quotaError("string too long")
			}
			// StrAppend reuses the accumulator's uncommitted capacity when this
			// header owns the append frontier (amortized O(1) for the
			// `s = s + x` idiom) and copies otherwise; aliases keep their old
			// content. PR #204 folded OP_STRING_APPEND into this handler and
			// lost the builder path, making the idiom O(n^2) again.
			vm.Push(a.StrAppend(b))
			return nil
		}
	}

	// Handle list concatenation (list + list) and append (list + any)
	if a.Type() == types.TYPE_LIST {
		var result types.Value
		var quota types.ErrorCode
		if b.Type() == types.TYPE_LIST {
			// list + list → concatenation (new list)
			result = a.Concat(b)
			quota = vm.Builtins.CheckListLimitForTask(vm.Context, result)
		} else {
			// list + any → append (new list)
			result = a.Append(b)
			quota = vm.Builtins.CheckEditLimitForTask(vm.Context, a, result, types.None, b)
		}
		// Toast's OP_ADD (execute.cc, 6505a7f) rejects a result whose
		// value_bytes exceeds max_list_value_bytes; equal is allowed.
		if quota != types.E_NONE {
			return vm.quotaError("list too large")
		}
		vm.Push(result)
		return nil
	}

	// PROMOTE_NUMBERS: mixed int/float -> float add (SIMPLE_BINARY).
	if vm.promoting() {
		if af, bf, ok := promoteNumericPair(a, b); ok {
			result := af + bf
			if math.IsNaN(result) || math.IsInf(result, 0) {
				return newMooError(types.E_FLOAT, "result is NaN or Inf")
			}
			vm.Push(types.NewFloat(result))
			return nil
		}
	}

	return addTypeMismatch(a.Type(), b.Type())
}

// addTypeMismatch reproduces Toast's OP_ADD E_TYPE report (execute.cc,
// "It assumes lhs is the type you really wanted"): which type it names as
// expected and which as got depends on the operand pair.
func addTypeMismatch(lhs, rhs types.TypeCode) MooError {
	isNum := func(t types.TypeCode) bool { return t == types.TYPE_INT || t == types.TYPE_FLOAT }
	switch {
	case lhs == types.TYPE_STR:
		return typeMismatchError(rhs, types.TYPE_STR)
	case rhs == types.TYPE_STR && !isNum(lhs):
		return typeMismatchError(lhs, types.TYPE_STR)
	case lhs == types.TYPE_INT:
		return typeMismatchError(rhs, types.TYPE_INT)
	case lhs == types.TYPE_FLOAT:
		return typeMismatchError(rhs, types.TYPE_FLOAT)
	case isNum(rhs):
		return typeMismatchError(lhs, rhs)
	default:
		return typeMismatchError(lhs, types.TYPE_INT, types.TYPE_FLOAT, types.TYPE_STR)
	}
}

// arithTypeMismatch reproduces the E_TYPE report of Toast's shared
// OP_MULT/OP_MINUS/OP_DIV/OP_MOD handler (execute.cc): it expects integer or
// float and names the lhs type when the lhs is not a number, else the rhs
// type, so a mixed 1.0 % 2 reports "got integer".
func arithTypeMismatch(lhs, rhs types.TypeCode) MooError {
	got := rhs
	if lhs != types.TYPE_INT && lhs != types.TYPE_FLOAT {
		got = lhs
	}
	return typeMismatchError(got, types.TYPE_INT, types.TYPE_FLOAT)
}

func (vm *VM) executeStringAppend() error {
	// OP_STRING_APPEND is retained for bytecode compatibility, but the
	// self-add peephole can route every kind of addition here. Keep a single
	// implementation so options, quotas, and arithmetic errors cannot drift.
	return vm.executeAdd()
}

func (vm *VM) executeSub() error {
	b := vm.Pop()
	a := vm.Pop()

	aIsInt := a.Type() == types.TYPE_INT
	bIsInt := b.Type() == types.TYPE_INT
	aIsFloat := a.Type() == types.TYPE_FLOAT
	bIsFloat := b.Type() == types.TYPE_FLOAT

	if aIsInt && bIsInt {
		vm.Push(types.NewInt(a.Int() - b.Int()))
		return nil
	}

	if aIsFloat && bIsFloat {
		result := a.Float() - b.Float()
		if math.IsNaN(result) || math.IsInf(result, 0) {
			return newMooError(types.E_FLOAT, "result is NaN or Inf")
		}
		vm.Push(types.NewFloat(result))
		return nil
	}

	// PROMOTE_NUMBERS: mixed int/float -> float subtract (SIMPLE_BINARY).
	if vm.promoting() {
		if af, bf, ok := promoteNumericPair(a, b); ok {
			result := af - bf
			if math.IsNaN(result) || math.IsInf(result, 0) {
				return newMooError(types.E_FLOAT, "result is NaN or Inf")
			}
			vm.Push(types.NewFloat(result))
			return nil
		}
	}

	return arithTypeMismatch(a.Type(), b.Type())
}

func (vm *VM) executeMul() error {
	b := vm.Pop()
	a := vm.Pop()

	aIsInt := a.Type() == types.TYPE_INT
	bIsInt := b.Type() == types.TYPE_INT
	aIsFloat := a.Type() == types.TYPE_FLOAT
	bIsFloat := b.Type() == types.TYPE_FLOAT

	if aIsInt && bIsInt {
		vm.Push(types.NewInt(a.Int() * b.Int()))
		return nil
	}

	if aIsFloat && bIsFloat {
		result := a.Float() * b.Float()
		if math.IsNaN(result) || math.IsInf(result, 0) {
			return newMooError(types.E_FLOAT, "result is NaN or Inf")
		}
		vm.Push(types.NewFloat(result))
		return nil
	}

	// PROMOTE_NUMBERS: mixed int/float -> float multiply (SIMPLE_BINARY).
	if vm.promoting() {
		if af, bf, ok := promoteNumericPair(a, b); ok {
			result := af * bf
			if math.IsNaN(result) || math.IsInf(result, 0) {
				return newMooError(types.E_FLOAT, "result is NaN or Inf")
			}
			vm.Push(types.NewFloat(result))
			return nil
		}
	}

	return arithTypeMismatch(a.Type(), b.Type())
}

func (vm *VM) executeDiv() error {
	b := vm.Pop()
	a := vm.Pop()

	aIsInt := a.Type() == types.TYPE_INT
	bIsInt := b.Type() == types.TYPE_INT
	aIsFloat := a.Type() == types.TYPE_FLOAT
	bIsFloat := b.Type() == types.TYPE_FLOAT

	// Pure int/int branch: b==0 -> E_DIV. Toast negates with wrap for a
	// divisor of -1, so INT64_MIN / -1 is INT64_MIN; Go's / already wraps
	// that way and does not trap.
	if aIsInt && bIsInt {
		if b.Int() == 0 {
			return newMooError(types.E_DIV, "division by zero")
		}
		vm.Push(types.NewInt(a.Int() / b.Int()))
		return nil
	}

	if aIsFloat && bIsFloat {
		af := a.Float()
		bf := b.Float()
		if bf == 0 {
			return newMooError(types.E_DIV, "division by zero")
		}
		result := af / bf
		if math.IsNaN(result) || math.IsInf(result, 0) {
			return newMooError(types.E_FLOAT, "result is NaN or Inf")
		}
		vm.Push(types.NewFloat(result))
		return nil
	}

	// PROMOTE_NUMBERS: mixed int/float -> promote both to float, then divide.
	// Divisor 0.0 -> E_DIV (before E_FLOAT); non-real result -> E_FLOAT.
	if vm.promoting() {
		if af, bf, ok := promoteNumericPair(a, b); ok {
			if bf == 0 {
				return newMooError(types.E_DIV, "division by zero")
			}
			result := af / bf
			if math.IsNaN(result) || math.IsInf(result, 0) {
				return newMooError(types.E_FLOAT, "result is NaN or Inf")
			}
			vm.Push(types.NewFloat(result))
			return nil
		}
	}

	return arithTypeMismatch(a.Type(), b.Type())
}

// floatModulo is Toast's do_modulus (numbers.cc) for a nonzero divisor. The
// second remainder preserves MOO rounding and the divisor's zero sign. The
// result is not checked, and a NaN prints its sign: fmod keeps that of a NaN
// operand and otherwise makes the x86-64 default NaN, which has a minus sign.
func floatModulo(n, d float64) float64 {
	result := math.Mod(math.Mod(n, d)+d, d)
	switch {
	case !math.IsNaN(result):
		return result
	case math.IsNaN(n):
		return n
	case math.IsNaN(d):
		return d
	}
	return math.Copysign(result, -1)
}

func (vm *VM) executeMod() error {
	b := vm.Pop()
	a := vm.Pop()

	aIsInt := a.Type() == types.TYPE_INT
	bIsInt := b.Type() == types.TYPE_INT
	aIsFloat := a.Type() == types.TYPE_FLOAT
	bIsFloat := b.Type() == types.TYPE_FLOAT

	if (!aIsInt && !aIsFloat) || (!bIsInt && !bIsFloat) {
		return arithTypeMismatch(a.Type(), b.Type())
	}
	// Mixed operands use the same float operation when promotion is enabled.
	if aIsInt != bIsInt && !vm.promoting() {
		return arithTypeMismatch(a.Type(), b.Type())
	}
	if aIsFloat || bIsFloat {
		af, _ := numericToFloat(a)
		bf, _ := numericToFloat(b)
		if bf == 0 {
			return newMooError(types.E_DIV, "modulo by zero")
		}
		vm.Push(types.NewFloat(floatModulo(af, bf)))
		return nil
	}

	if b.Int() == 0 {
		return newMooError(types.E_DIV, "modulo by zero")
	}

	// Both ints — floored modulo
	result := a.Int() % b.Int()
	if result != 0 && (result < 0) != (b.Int() < 0) {
		result += b.Int()
	}
	vm.Push(types.NewInt(result))
	return nil
}

func (vm *VM) executePow() error {
	b := vm.Pop()
	a := vm.Pop()

	aIsInt := a.Type() == types.TYPE_INT
	bIsInt := b.Type() == types.TYPE_INT
	aIsFloat := a.Type() == types.TYPE_FLOAT
	bIsFloat := b.Type() == types.TYPE_FLOAT

	var af, bf float64
	if aIsInt {
		af = float64(a.Int())
	} else if aIsFloat {
		af = a.Float()
	} else {
		return newMooError(types.E_TYPE, "invalid operands for ^")
	}
	if bIsInt {
		bf = float64(b.Int())
	} else if bIsFloat {
		bf = b.Float()
	} else {
		return newMooError(types.E_TYPE, "invalid operands for ^")
	}

	// Strict: int ^ float is E_TYPE. Under PROMOTE_NUMBERS, it becomes a legal
	// float pow (both operands already coerced to af/bf above; falls through to
	// the floating-point path below, which returns E_FLOAT on a non-real result).
	if aIsInt && bIsFloat && !vm.promoting() {
		return newMooError(types.E_TYPE, "invalid operands for ^")
	}
	if bIsFloat {
		af, bf = reduceExactPower(af, bf)
	}

	if aIsInt && bIsInt {
		// PROMOTE_NUMBERS: int ^ (negative int) returns a raw float pow
		// (Toast mongoose do_power, PROMOTE branch). NO E_DIV special-case
		// (0 ^ -1 -> +Inf as a float) and NO IS_REAL/E_FLOAT rejection.
		// Non-negative int exponents stay integer (handled below, unchanged).
		if vm.promoting() && b.Int() < 0 {
			vm.Push(types.NewFloat(builtins.FloatPower(af, bf)))
			return nil
		}
		if b.Int() < 0 {
			// Toast semantics: 0 ^ negative is division by zero.
			if a.Int() == 0 {
				return newMooError(types.E_DIV, "division by zero")
			}
			vm.Push(types.NewInt(intPowNegative(a.Int(), b.Int())))
			return nil
		}

		vm.Push(types.NewInt(intPowNonnegative(a.Int(), b.Int())))
		return nil
	}

	var result float64
	// Keep math.Pow's direct square root and reciprocal square root.
	if af > 0 && af < 0x1p-1022 && math.Abs(bf) != 0.5 && !math.IsNaN(bf) && bf != math.Trunc(bf) {
		result = subnormalPower(af, bf)
	} else {
		result = builtins.FloatPower(af, bf)
	}

	if math.IsNaN(result) || math.IsInf(result, 0) {
		return newMooError(types.E_FLOAT, "result is NaN or Inf")
	}
	// Toast checks errno after pow(), and libm reports ERANGE when a finite
	// nonzero base underflows to zero (2.0 ^ -2000), so that is E_FLOAT too.
	// A zero base (0.0 ^ 2.0) is an exact zero, not an underflow.
	if result == 0 && af != 0 && !math.IsInf(af, 0) && !math.IsInf(bf, 0) {
		return newMooError(types.E_FLOAT, "result underflows to zero")
	}

	vm.Push(types.NewFloat(result))
	return nil
}

// subnormalPower avoids passing a subnormal to the logarithm in math.Pow.
// Write x = m * 2^e, then separate e*y into an integer scale and a small
// residual. FMA retains the low bits that rounding e*y first would lose.
func subnormalPower(x, y float64) float64 {
	// x < 2^-1022, so beyond these bounds even the largest base
	// must underflow to zero or overflow. Bound the integer conversion too.
	if y >= 2 {
		return 0
	}
	if y <= -2 {
		return math.Inf(1)
	}
	m, e := math.Frexp(x)
	scale := math.RoundToEven(float64(e) * y)
	fraction := math.FMA(float64(e), y, -scale)
	return math.Ldexp(math.Pow(m, y)*math.Exp2(fraction), int(scale))
}

func intPowNonnegative(base, exp int64) int64 {
	result := int64(1)
	for exp > 0 {
		if exp&1 == 1 {
			result *= base
		}
		exp >>= 1
		if exp > 0 {
			base *= base
		}
	}
	return result
}

// intPowNegative is Toast's do_power for an integer base other than 0 and a
// negative integer exponent: 1 stays 1, -1 takes the sign of the exponent's
// exact parity, and every other base truncates to 0. Deciding by parity rather
// than math.Pow keeps exponents beyond 2^53 exact.
func intPowNegative(base, exp int64) int64 {
	switch base {
	case 1:
		return 1
	case -1:
		if exp&1 != 0 {
			return -1
		}
		return 1
	default:
		return 0
	}
}

func (vm *VM) executeNeg() error {
	a := vm.Pop()

	if a.Type() == types.TYPE_INT {
		vm.Push(types.NewInt(-a.Int()))
		return nil
	}

	if a.Type() == types.TYPE_FLOAT {
		vm.Push(types.NewFloat(-a.Float()))
		return nil
	}

	return typeMismatchError(a.Type(), types.TYPE_INT, types.TYPE_FLOAT)
}
