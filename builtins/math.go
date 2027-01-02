package builtins

import (
	"fmt"
	"math"
	"math/rand"
	"strings"

	"github.com/MongooseMoo/barn/internal/floattext"
	"github.com/MongooseMoo/barn/types"
)

// ============================================================================
// LAYER 7.3: MATH BUILTINS
// ============================================================================

// builtinAbs returns absolute value
// abs(number) -> int|float
func builtinAbs(ctx *Execution, args []types.Value) types.Result {
	value, ok := absValue(args[0])
	if !ok {
		return types.Err(types.E_TYPE)
	}
	return types.Ok(value)
}

func absValue(value types.Value) (types.Value, bool) {
	switch value.Type() {
	case types.TYPE_INT:
		if value.Int() < 0 {
			// Deliberately preserve two's-complement overflow for MinInt64;
			// Toast's bf_abs has the same behavior.
			return types.NewInt(-value.Int()), true
		}
		return value, true
	case types.TYPE_FLOAT:
		return types.NewFloat(math.Abs(value.Float())), true
	default:
		return types.None, false
	}
}

// builtinMin returns the smallest value
// min(num1, num2, ...) -> int|float
func builtinMin(ctx *Execution, args []types.Value) types.Result {
	switch args[0].Type() {
	case types.TYPE_INT:
		minVal := args[0]
		for i := 1; i < len(args); i++ {
			if args[i].Type() != types.TYPE_INT {
				return types.Err(types.E_TYPE)
			}
			if args[i].Int() < minVal.Int() {
				minVal = args[i]
			}
		}
		return types.Ok(minVal)
	case types.TYPE_FLOAT:
		minVal := args[0]
		for i := 1; i < len(args); i++ {
			if args[i].Type() != types.TYPE_FLOAT {
				return types.Err(types.E_TYPE)
			}
			if args[i].Float() < minVal.Float() {
				minVal = args[i]
			}
		}
		return types.Ok(minVal)
	default:
		return types.Err(types.E_TYPE)
	}
}

// builtinMax returns the largest value
// max(num1, num2, ...) -> int|float
func builtinMax(ctx *Execution, args []types.Value) types.Result {
	switch args[0].Type() {
	case types.TYPE_INT:
		maxVal := args[0]
		for i := 1; i < len(args); i++ {
			if args[i].Type() != types.TYPE_INT {
				return types.Err(types.E_TYPE)
			}
			if args[i].Int() > maxVal.Int() {
				maxVal = args[i]
			}
		}
		return types.Ok(maxVal)
	case types.TYPE_FLOAT:
		maxVal := args[0]
		for i := 1; i < len(args); i++ {
			if args[i].Type() != types.TYPE_FLOAT {
				return types.Err(types.E_TYPE)
			}
			if args[i].Float() > maxVal.Float() {
				maxVal = args[i]
			}
		}
		return types.Ok(maxVal)
	default:
		return types.Err(types.E_TYPE)
	}
}

// builtinRandom returns a random integer
// random() -> int (32-bit)
// random(max) -> int (1 to max)
// random(min, max) -> int (min to max)
func builtinRandom(ctx *Execution, args []types.Value) types.Result {
	switch len(args) {
	case 0:
		// Random positive integer in full 64-bit range [1, MaxInt64]
		// Use Int64N(MaxInt64) which gives [0, MaxInt64-1], then add 1
		const maxInt64 = 9223372036854775807
		return types.Ok(types.NewInt(sharedRandom.int64N(maxInt64) + 1))

	case 1:
		// Random in [1, max]
		if args[0].Type() != types.TYPE_INT {
			return types.Err(types.E_TYPE)
		}
		maxV := args[0].Int()
		if maxV <= 0 {
			return types.Err(types.E_INVARG) // Must be positive
		}
		return types.Ok(types.NewInt(sharedRandom.int64N(maxV) + 1))

	case 2:
		// Random in [min, max]
		if args[0].Type() != types.TYPE_INT || args[1].Type() != types.TYPE_INT {
			return types.Err(types.E_TYPE)
		}
		minV := args[0].Int()
		maxV := args[1].Int()
		if minV > maxV {
			return types.Err(types.E_INVARG)
		}

		// Compute the inclusive width in unsigned arithmetic. A zero width means
		// the range spans all 2^64 int64 bit patterns.
		width := uint64(maxV) - uint64(minV) + 1
		var offset uint64
		if width == 0 {
			offset = sharedRandom.uint64()
		} else {
			offset = sharedRandom.uint64N(width)
		}
		return types.Ok(types.NewInt(int64(uint64(minV) + offset)))

	default:
		return types.Err(types.E_ARGS)
	}
}

// mathFuncResult maps f(x) to what Toast's MATH_FUNC macro (src/numbers.cc)
// returns: E_INVARG when the C library reports a domain error (EDOM), E_FLOAT
// on a range error or any other non-finite result. A NaN result is a domain
// error except for a NaN argument, which no C library function reports.
func mathFuncResult(x float64, f func(float64) float64) types.Result {
	result := f(x)
	if math.IsNaN(result) && !math.IsNaN(x) {
		return types.Err(types.E_INVARG)
	}
	return finiteResult(result)
}

// trigResult is mathFuncResult for sin, cos and tan, whose NaN result for an
// infinite argument reaches Toast without EDOM.
func trigResult(x float64, f func(float64) float64) types.Result {
	return finiteResult(f(x))
}

func finiteResult(result float64) types.Result {
	if !floatIsReal(result) {
		return types.Err(types.E_FLOAT)
	}
	return types.Ok(types.NewFloat(result))
}

// builtinSqrt returns square root
// sqrt(value) -> float
func builtinSqrt(ctx *Execution, args []types.Value) types.Result {
	return mathFuncResult(numberFloat(args[0]), math.Sqrt)
}

// builtinSin returns sine of angle (radians)
// sin(angle) -> float
func builtinSin(ctx *Execution, args []types.Value) types.Result {
	return trigResult(numberFloat(args[0]), mathSin)
}

// builtinCos returns cosine of angle (radians)
// cos(angle) -> float
func builtinCos(ctx *Execution, args []types.Value) types.Result {
	return trigResult(numberFloat(args[0]), mathCos)
}

// builtinTan returns tangent of angle (radians)
// tan(angle) -> float
func builtinTan(ctx *Execution, args []types.Value) types.Result {
	return trigResult(numberFloat(args[0]), mathTan)
}

// builtinAsin returns arc sine
// asin(value) -> float
func builtinAsin(ctx *Execution, args []types.Value) types.Result {
	return mathFuncResult(numberFloat(args[0]), mathAsin)
}

// builtinAcos returns arc cosine
// acos(value) -> float
func builtinAcos(ctx *Execution, args []types.Value) types.Result {
	return mathFuncResult(numberFloat(args[0]), mathAcos)
}

// mathAtan2 takes the sign from y because Go's quadrant test cannot
// distinguish +0 from -0 when y/x underflows with negative x.
func mathAtan2(y, x float64) float64 {
	return math.Copysign(math.Atan2(y, x), y)
}

// builtinAtan returns arc tangent
// atan(value) -> float
// atan(y, x) -> float (two-argument form)
func builtinAtan(ctx *Execution, args []types.Value) types.Result {
	if len(args) == 1 {
		return finiteResult(math.Atan(numberFloat(args[0])))
	}
	y, x := numberFloat(args[0]), numberFloat(args[1])
	result := mathAtan2(y, x)
	if result == 0 && y != 0 && !math.IsInf(x, 0) {
		// glibc's atan2 sets ERANGE when a nonzero y underflows to a zero
		// result (subnormal results do not), and Toast's bf_atan raises
		// E_FLOAT on any errno. The atan2() builtin ignores errno.
		return types.Err(types.E_FLOAT)
	}
	return finiteResult(result)
}

// builtinSinh returns hyperbolic sine
// sinh(value) -> float
func builtinSinh(ctx *Execution, args []types.Value) types.Result {
	return mathFuncResult(numberFloat(args[0]), mathSinh)
}

// builtinCosh returns hyperbolic cosine
// cosh(value) -> float
func builtinCosh(ctx *Execution, args []types.Value) types.Result {
	return mathFuncResult(numberFloat(args[0]), mathCosh)
}

// builtinTanh returns hyperbolic tangent
// tanh(value) -> float
func builtinTanh(ctx *Execution, args []types.Value) types.Result {
	return mathFuncResult(numberFloat(args[0]), math.Tanh)
}

// builtinExp returns e raised to power
// exp(value) -> float
func builtinExp(ctx *Execution, args []types.Value) types.Result {
	return finiteResult(expValue(numberFloat(args[0])))
}

// Both dispatch paths reject nonfinite results. Treat underflow to zero
// the same way, except for exp(-Inf), whose zero is exact.
func expValue(x float64) float64 {
	result := mathExp(x)
	if result == 0 && !math.IsInf(x, -1) {
		return math.NaN()
	}
	return result
}

// builtinLog returns natural logarithm
// log(value) -> float
func builtinLog(ctx *Execution, args []types.Value) types.Result {
	return mathFuncResult(numberFloat(args[0]), mathLog)
}

// builtinLog10 returns base-10 logarithm
// log10(value) -> float
func builtinLog10(ctx *Execution, args []types.Value) types.Result {
	return mathFuncResult(numberFloat(args[0]), mathLog10)
}

// builtinCeil rounds up to nearest integer
// ceil(float) -> float
func builtinCeil(ctx *Execution, args []types.Value) types.Result {
	return mathFuncResult(numberFloat(args[0]), math.Ceil)
}

// builtinFloor rounds down to nearest integer
// floor(float) -> float
func builtinFloor(ctx *Execution, args []types.Value) types.Result {
	return mathFuncResult(numberFloat(args[0]), math.Floor)
}

// builtinTrunc truncates towards zero
// trunc(float) -> float
func builtinTrunc(ctx *Execution, args []types.Value) types.Result {
	return finiteResult(math.Trunc(numberFloat(args[0])))
}

// builtinFloatstr formats a float as a string
// floatstr(float, precision [, scientific]) -> str
func builtinFloatstr(ctx *Execution, args []types.Value) types.Result {
	f := args[0].Float()

	if args[1].Type() != types.TYPE_INT {
		return types.Err(types.E_TYPE)
	}
	// ToastStunt converts the MOO integer to a signed 32-bit int before clamping.
	const maxPrecision = 21
	precision := int(int32(args[1].Int()))
	if precision < 0 {
		return types.Err(types.E_INVARG)
	}
	precision = min(precision, maxPrecision)

	scientific := false
	if len(args) == 3 {
		scientific = args[2].Truthy()
	}

	var result string
	if !floatIsReal(f) {
		// printf writes "inf" and "nan" with a minus sign but no plus sign.
		result = strings.TrimSuffix(floattext.Format(f), ".0")
	} else if scientific {
		result = fmt.Sprintf("%.*e", precision, f)
	} else {
		result = fmt.Sprintf("%.*f", precision, f)
	}

	return types.Ok(types.NewStr(result))
}

// ============================================================================
// HELPER FUNCTIONS
// ============================================================================

// toNumericFloat converts a value to float64 for math operations
// Returns NaN if not numeric
func builtinAcosh(ctx *Execution, args []types.Value) types.Result {
	return mathFuncResult(numberFloat(args[0]), math.Acosh)
}

func builtinAsinh(ctx *Execution, args []types.Value) types.Result {
	return mathFuncResult(numberFloat(args[0]), math.Asinh)
}

func builtinAtanh(ctx *Execution, args []types.Value) types.Result {
	return mathFuncResult(numberFloat(args[0]), math.Atanh)
}

func builtinAtan2(ctx *Execution, args []types.Value) types.Result {
	y, x := numberFloat(args[0]), numberFloat(args[1])
	if math.IsNaN(x) {
		return types.Ok(types.NewFloat(x)) // the C library keeps the NaN's sign
	}
	if math.IsNaN(y) {
		return types.Ok(types.NewFloat(y))
	}
	return types.Ok(types.NewFloat(mathAtan2(y, x)))
}

func builtinCbrt(ctx *Execution, args []types.Value) types.Result {
	return mathFuncResult(numberFloat(args[0]), math.Cbrt)
}

func builtinRound(ctx *Execution, args []types.Value) types.Result {
	return types.Ok(types.NewFloat(math.Round(numberFloat(args[0]))))
}

// numberFloat reads a math builtin argument. An INT arrives only when its
// PromotedFloat signature admitted it under PROMOTE_NUMBERS; the Mongoose fork
// converts it with (double) and runs the float code on it.
func numberFloat(v types.Value) float64 {
	if v.Type() == types.TYPE_INT {
		return float64(v.Int())
	}
	return v.Float()
}

// builtinFrandom returns a random float between its bounds
// frandom([min, ] max) -> float
// frandom(min, max, precision) -> float rounded to precision decimal places
func builtinFrandom(ctx *Execution, args []types.Value) types.Result {
	var min float64
	var max float64
	if len(args) == 1 {
		if args[0].Type() != types.TYPE_FLOAT {
			return types.Err(types.E_TYPE)
		}
		min = 0.0
		max = args[0].Float()
	} else {
		if args[0].Type() != types.TYPE_FLOAT {
			return types.Err(types.E_TYPE)
		}
		if args[1].Type() != types.TYPE_FLOAT {
			return types.Err(types.E_TYPE)
		}
		min = args[0].Float()
		max = args[1].Float()
	}
	if len(args) == 3 {
		precision := args[2].Int()
		if precision < 0 || precision > 15 {
			return types.Err(types.E_INVARG)
		}
		// Rounding can step outside the bounds; Toast clamps the result.
		scale := math.Pow(10, float64(precision))
		f := math.Round(floatBetween(min, max, rand.Float64())*scale) / scale
		if !math.IsNaN(f) {
			f = math.Min(math.Max(f, math.Min(min, max)), math.Max(min, max))
		}
		return types.Ok(types.NewFloat(f))
	}
	f := rand.Float64()
	if math.IsInf(max-min, 0) && !math.IsInf(min, 0) && !math.IsInf(max, 0) {
		return types.Ok(types.NewFloat(min*(1-f) + max*f))
	}
	return types.Ok(types.NewFloat(floatBetween(min, max, f)))
}

// floatBetween is Toast's min + f * (max - min) with the sign x86-64 gives a
// NaN result: that of a NaN operand, and a minus sign when there is none.
func floatBetween(min, max, f float64) float64 {
	switch result := min + float64(f*(max-min)); {
	case math.IsNaN(max):
		return max
	case math.IsNaN(min):
		return min
	case math.IsNaN(result):
		return math.Copysign(result, -1)
	default:
		return result
	}
}

func builtinReseedRandom(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}
	if err := sharedRandom.reseed(); err != nil {
		return types.Err(types.E_INVARG)
	}
	return types.Ok(types.NewInt(0))
}

func builtinChr(ctx *Execution, args []types.Value) types.Result {
	// Toast registers chr() with an arity of 0..N. Keep the empty call and
	// variadic forms valid; appendValue also deliberately handles nested lists.
	var out strings.Builder
	limit := ctx.Session.maxStringConcatFor(ctx.Context)
	fits := func(size int) bool {
		return limit <= 0 || size <= limit-out.Len()
	}

	var appendValue func(v types.Value) types.ErrorCode
	appendValue = func(v types.Value) types.ErrorCode {
		switch v.Type() {
		case types.TYPE_INT:
			n := v.Int()
			if n < 0 || n > 255 {
				return types.E_INVARG
			}
			if !ctx.IsWizard() && (n < 32 || n > 254) {
				return types.E_INVARG
			}
			if !fits(1) {
				return types.E_QUOTA
			}
			out.WriteByte(byte(n))
		case types.TYPE_STR:
			s := v.Str()
			if !fits(len(s)) {
				return types.E_QUOTA
			}
			out.WriteString(s)
		case types.TYPE_LIST:
			for i := 1; i <= v.Len(); i++ {
				if err := appendValue(v.Get(i)); err != types.E_NONE {
					return err
				}
			}
		default:
			return types.E_INVARG
		}
		return types.E_NONE
	}

	for _, arg := range args {
		err := appendValue(arg)
		if err == types.E_QUOTA {
			return ctx.spaceResult()
		}
		if err != types.E_NONE {
			return types.Err(err)
		}
	}
	// Toast validates the whole input before copying the stream as a C string.
	s := out.String()
	if nul := strings.IndexByte(s, 0); nul >= 0 {
		s = strings.Clone(s[:nul])
	}
	return types.Ok(types.NewStr(s))
}

func builtinAllMembers(ctx *Execution, args []types.Value) types.Result {
	if len(args) < 2 || len(args) > 3 {
		return types.Err(types.E_ARGS)
	}
	if args[1].Type() != types.TYPE_LIST {
		return types.Err(types.E_TYPE)
	}
	list := args[1]
	caseMatters := true
	if len(args) == 3 {
		caseMatters = args[2].Truthy()
	}
	needle := args[0]
	equal := types.Value.Equal
	if ctx != nil && ctx.RuntimeOptions.PromoteNumbers {
		equal = func(a, b types.Value) bool { return types.PromotedEqual(a, b, types.Value.Equal) }
	}
	// all_members() is a threaded builtin (see threaded.go).
	return backgroundValue(ctx, func() types.Value {
		result := make([]types.Value, 0)
		for i, item := range list.Elements() {
			matched := false
			if !caseMatters {
				if needle.Type() == types.TYPE_STR && item.Type() == types.TYPE_STR {
					matched = strings.EqualFold(needle.Str(), item.Str())
				}
			} else {
				matched = equal(needle, item)
			}
			if matched {
				result = append(result, types.NewInt(int64(i+1)))
			}
		}
		return types.NewList(result)
	}, needle, list)
}

func builtinDistance(ctx *Execution, args []types.Value) types.Result {
	a := args[0]
	if args[1].Type() != types.TYPE_LIST {
		return types.Err(types.E_TYPE)
	}
	b := args[1]
	dimensions := a.Len()
	if b.Len() != dimensions {
		return types.Err(types.E_INVARG)
	}
	// Toast sums the squared deltas in coordinate order and returns the
	// square root unchecked: a sum that overflows is inf.0, and one that
	// underflows is 0.0. The explicit conversion keeps each square rounded
	// on its own, so ARM64 does not fuse it into the sum.
	var sumSquares float64
	aElements, bElements := a.Elements(), b.Elements()
	for i := 0; i < dimensions; i++ {
		var av float64
		switch item := aElements[i]; item.Type() {
		case types.TYPE_INT:
			av = float64(item.Int())
		case types.TYPE_FLOAT:
			av = item.Float()
		default:
			return types.Err(types.E_TYPE)
		}
		var bv float64
		switch item := bElements[i]; item.Type() {
		case types.TYPE_INT:
			bv = float64(item.Int())
		case types.TYPE_FLOAT:
			bv = item.Float()
		default:
			return types.Err(types.E_TYPE)
		}
		delta := bv - av
		sumSquares += float64(delta * delta)
	}
	return types.Ok(types.NewFloat(math.Sqrt(sumSquares)))
}

func builtinRelativeHeading(ctx *Execution, args []types.Value) types.Result {
	a := args[0]
	if args[1].Type() != types.TYPE_LIST {
		return types.Err(types.E_TYPE)
	}
	b := args[1]
	// Coordinates past the third are ignored.
	if a.Len() < 3 || b.Len() < 3 {
		return types.Err(types.E_INVARG)
	}
	if a.Get(1).Type() != types.TYPE_FLOAT {
		return types.Err(types.E_TYPE)
	}
	ax := a.Get(1).Float()
	if a.Get(2).Type() != types.TYPE_FLOAT {
		return types.Err(types.E_TYPE)
	}
	ay := a.Get(2).Float()
	if a.Get(3).Type() != types.TYPE_FLOAT {
		return types.Err(types.E_TYPE)
	}
	az := a.Get(3).Float()
	if b.Get(1).Type() != types.TYPE_FLOAT {
		return types.Err(types.E_TYPE)
	}
	bx := b.Get(1).Float()
	if b.Get(2).Type() != types.TYPE_FLOAT {
		return types.Err(types.E_TYPE)
	}
	by := b.Get(2).Float()
	if b.Get(3).Type() != types.TYPE_FLOAT {
		return types.Err(types.E_TYPE)
	}
	bz := b.Get(3).Float()

	dx := bx - ax
	dy := by - ay
	dz := bz - az
	headingX, headingY := dx, dy
	if math.IsInf(dx, 0) || math.IsInf(dy, 0) || math.IsInf(dz, 0) {
		// Halve both points before subtraction so finite coordinates give finite deltas.
		dx = bx*0.5 - ax*0.5
		dy = by*0.5 - ay*0.5
		dz = bz*0.5 - az*0.5
		if math.IsInf(headingX, 0) || math.IsInf(headingY, 0) {
			headingX, headingY = dx, dy
		}
	}

	xy := mathAtan2(headingY, headingX) * 57.2957795130823
	if xy < 0.0 {
		xy += 360.0
	}
	horizontal := math.Hypot(dx, dy)
	if math.IsInf(horizontal, 0) {
		// The horizontal norm can overflow even when both deltas are finite.
		horizontal = math.Hypot(dx*0.5, dy*0.5)
		dz *= 0.5
	}
	if math.IsNaN(dx) || math.IsNaN(dy) {
		horizontal = math.NaN() // math.Hypot ignores a NaN beside an infinity
	}
	z := mathAtan2(dz, horizontal) * 57.2957795130823

	return types.Ok(types.NewList2(types.NewInt(int64(cInt(xy))), types.NewInt(int64(cInt(z)))))
}

// cInt is C's (int)f on x86-64: truncation, and the smallest int for NaN and
// for every value an int cannot hold.
func cInt(f float64) int32 {
	if f > math.MinInt32-1 && f < math.MaxInt32+1 {
		return int32(f)
	}
	return math.MinInt32
}

func builtinSimplexNoise(ctx *Execution, args []types.Value) types.Result {
	coords := args[0].Elements()
	for _, coord := range coords {
		if coord.Type() != types.TYPE_FLOAT {
			return types.Err(types.E_TYPE)
		}
	}
	var noise float64
	switch len(coords) {
	case 1:
		noise = simplex1(coords[0].Float())
	case 2:
		noise = simplex2(coords[0].Float(), coords[1].Float())
	case 3:
		noise = simplex3(coords[0].Float(), coords[1].Float(), coords[2].Float())
	case 4:
		noise = simplex4(coords[0].Float(), coords[1].Float(), coords[2].Float(), coords[3].Float())
	default:
		return types.Ok(types.NewErr(types.E_TYPE))
	}
	return types.Ok(types.NewFloat(noise))
}

func mathDescriptors() []Descriptor {
	return []Descriptor{
		function("all_members", Ambient, builtinAllMembers, 2, 2, -1, 4),
		function("chr", Ambient, builtinChr, 0, -1).repeatable(),
		function("abs", Pure, builtinAbs, 1, 1, -2),
		function("min", Pure, builtinMin, 1, -1, -2).frameless(),
		function("max", Pure, builtinMax, 1, -1, -2).frameless(),
		function("random", Ambient, builtinRandom, 0, 2, 0, 0).repeatable(),
		function("frandom", Ambient, builtinFrandom, 1, 3, 9, 9, 0).repeatable(),
		function("reseed_random", Ambient, builtinReseedRandom, 0, 0).withEffect(Irreversible, HoldGate),
		function("sqrt", Ambient, builtinSqrt, 1, 1, 9).promotedFloat().memoized(),
		function("sin", Ambient, builtinSin, 1, 1, 9).promotedFloat().memoized(),
		function("cos", Ambient, builtinCos, 1, 1, 9).promotedFloat().memoized(),
		function("tan", Ambient, builtinTan, 1, 1, 9).promotedFloat().memoized(),
		function("asin", Ambient, builtinAsin, 1, 1, 9).promotedFloat().memoized(),
		function("acos", Ambient, builtinAcos, 1, 1, 9).promotedFloat().memoized(),
		function("acosh", Ambient, builtinAcosh, 1, 1, 9).promotedFloat().memoized(),
		function("atan", Ambient, builtinAtan, 1, 2, 9, 9).promotedFloat().memoized(),
		function("atan2", Ambient, builtinAtan2, 2, 2, 9, 9).promotedFloat().memoized(),
		function("asinh", Ambient, builtinAsinh, 1, 1, 9).promotedFloat().memoized(),
		function("atanh", Ambient, builtinAtanh, 1, 1, 9).promotedFloat().memoized(),
		function("sinh", Ambient, builtinSinh, 1, 1, 9).promotedFloat().memoized(),
		function("cosh", Ambient, builtinCosh, 1, 1, 9).promotedFloat().memoized(),
		function("tanh", Ambient, builtinTanh, 1, 1, 9).promotedFloat().memoized(),
		function("exp", Ambient, builtinExp, 1, 1, 9).promotedFloat().memoized(),
		function("log", Ambient, builtinLog, 1, 1, 9).promotedFloat().memoized(),
		function("log10", Ambient, builtinLog10, 1, 1, 9).promotedFloat().memoized(),
		function("cbrt", Ambient, builtinCbrt, 1, 1, 9).promotedFloat().memoized(),
		function("round", Ambient, builtinRound, 1, 1, 9).promotedFloat().memoized(),
		function("ceil", Ambient, builtinCeil, 1, 1, 9).promotedFloat().memoized(),
		function("floor", Ambient, builtinFloor, 1, 1, 9).promotedFloat().memoized(),
		function("trunc", Ambient, builtinTrunc, 1, 1, 9).promotedFloat().memoized(),
		function("floatstr", Pure, builtinFloatstr, 2, 3, 9, 0, -1),
		function("distance", Pure, builtinDistance, 2, 2, 4, 4),
		function("relative_heading", Pure, builtinRelativeHeading, 2, 2, 4, 4),
		function("simplex_noise", Pure, builtinSimplexNoise, 1, 1, 4),
	}
}
