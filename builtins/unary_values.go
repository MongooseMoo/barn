package builtins

import (
	"math"

	"github.com/MongooseMoo/barn/types"
)

// unaryValues lists the native builtins whose one-argument call the VM makes
// without an Execution or a Result. value answers false for an argument or
// outcome that regular dispatch must handle, every error included. argType is
// the registered type of the argument.
var unaryValues = []struct {
	fn      BuiltinFunc
	argType int64
	value   func(types.Value) (types.Value, bool)
}{
	{builtinTypeof, argAny, func(value types.Value) (types.Value, bool) { return typeOfValue(value), true }},
	{builtinLength, argAny, lengthValue},
	{builtinReverse, argAny, reverseValue},
	{builtinValueBytes, argAny, func(value types.Value) (types.Value, bool) {
		// WAIF sizing needs the transaction's view of its properties.
		if value.MayHoldFinalizable() {
			return types.None, false
		}
		return types.NewInt(int64(types.ValueBytes(value))), true
	}},
	{builtinToint, argAny, tointValue},
	{builtinTofloat, argAny, tofloatValue},
	{builtinToobj, argAny, toobjValue},
	{builtinAbs, argNumeric, absValue},
	{builtinSqrt, int64(types.TYPE_FLOAT), floatValue(math.Sqrt)},
	{builtinSin, int64(types.TYPE_FLOAT), floatValue(mathSin)},
	{builtinCos, int64(types.TYPE_FLOAT), floatValue(mathCos)},
	{builtinTan, int64(types.TYPE_FLOAT), floatValue(mathTan)},
	{builtinAsin, int64(types.TYPE_FLOAT), floatValue(mathAsin)},
	{builtinAcos, int64(types.TYPE_FLOAT), floatValue(mathAcos)},
	{builtinAtan, int64(types.TYPE_FLOAT), floatValue(math.Atan)},
	{builtinSinh, int64(types.TYPE_FLOAT), floatValue(mathSinh)},
	{builtinCosh, int64(types.TYPE_FLOAT), floatValue(mathCosh)},
	{builtinTanh, int64(types.TYPE_FLOAT), floatValue(math.Tanh)},
	{builtinAsinh, int64(types.TYPE_FLOAT), floatValue(math.Asinh)},
	{builtinAcosh, int64(types.TYPE_FLOAT), floatValue(math.Acosh)},
	{builtinAtanh, int64(types.TYPE_FLOAT), floatValue(math.Atanh)},
	{builtinLog, int64(types.TYPE_FLOAT), floatValue(mathLog)},
	{builtinLog10, int64(types.TYPE_FLOAT), floatValue(mathLog10)},
	{builtinCbrt, int64(types.TYPE_FLOAT), floatValue(math.Cbrt)},
	{builtinCeil, int64(types.TYPE_FLOAT), floatValue(math.Ceil)},
	{builtinFloor, int64(types.TYPE_FLOAT), floatValue(math.Floor)},
	{builtinRound, int64(types.TYPE_FLOAT), floatValue(math.Round)},
	{builtinTrunc, int64(types.TYPE_FLOAT), floatValue(math.Trunc)},
	{builtinExp, int64(types.TYPE_FLOAT), floatValue(func(x float64) float64 {
		if result := mathExp(x); result != 0 {
			return result
		}
		return math.NaN() // builtinExp raises for an underflow to zero
	})},
}

// floatValue adapts a float function: a FLOAT argument with a finite result.
// mathFuncResult's errors, and the INT that PROMOTE_NUMBERS admits, are left
// to regular dispatch.
func floatValue(f func(float64) float64) func(types.Value) (types.Value, bool) {
	return func(value types.Value) (types.Value, bool) {
		if value.Type() != types.TYPE_FLOAT {
			return types.None, false
		}
		result := f(value.Float())
		return types.NewFloat(result), !math.IsNaN(result) && !math.IsInf(result, 0)
	}
}
