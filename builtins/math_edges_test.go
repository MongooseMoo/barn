package builtins

import (
	"math"
	"strconv"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestFrandomWideFiniteBounds(t *testing.T) {
	ctx := newTestExecution()
	for _, bounds := range [][2]float64{{-1e308, 1e308}, {math.MaxFloat64, -math.MaxFloat64}} {
		args := []types.Value{types.NewFloat(bounds[0]), types.NewFloat(bounds[1])}
		result := admitTestBuiltin("frandom", ctx, args)
		if result.IsError() {
			t.Fatalf("frandom(%v) failed: %v", bounds, result.Error)
		}
		if got := result.Val.Float(); !(got >= min(bounds[0], bounds[1]) && got <= max(bounds[0], bounds[1])) {
			t.Fatalf("frandom(%v) = %v, want a value within the bounds", bounds, got)
		}
	}
}

// TestDistanceExtremeFiniteCoordinates pins rows observed on the stock WSL
// Toast oracle (ToastStunt 2.8.0_7, issue #2136): bf_distance squares each
// delta and returns sqrt of their sum unchecked, so an overflowing sum is
// inf.0 and an underflowing one is 0.0; neither is an error.
func TestDistanceExtremeFiniteCoordinates(t *testing.T) {
	ctx := newTestExecution()
	zero := types.NewList([]types.Value{types.NewInt(0), types.NewInt(0)})
	floats := func(values ...float64) types.Value {
		list := make([]types.Value, len(values))
		for i, value := range values {
			list[i] = types.NewFloat(value)
		}
		return types.NewList(list)
	}
	tiny := math.SmallestNonzeroFloat64
	tests := []struct {
		name  string
		left  types.Value
		right types.Value
		want  string
	}{
		{"issue 2136 fuzz input", types.NewList([]types.Value{types.NewFloat(3e300), types.NewFloat(1.0)}),
			types.NewList([]types.Value{types.NewInt(255), types.NewInt(255)}), "inf.0"},
		{"sum of squares overflows", zero, floats(3e200, 4e200), "inf.0"},
		{"square underflows", zero, floats(1e-200, 0), "0.0"},
		{"subnormal squares underflow", floats(0, 0, 0, 0), floats(tiny, tiny, tiny, tiny), "0.0"},
		{"coordinate difference overflows", floats(-math.MaxFloat64), floats(math.MaxFloat64), "inf.0"},
		{"mixed coordinates", types.NewList([]types.Value{types.NewInt(1), types.NewFloat(2.5), types.NewInt(-3)}),
			types.NewList([]types.Value{types.NewFloat(4.25), types.NewInt(-6), types.NewInt(7)}), "13.52081728299"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result := admitTestBuiltin("distance", ctx, []types.Value{test.left, test.right})
			if result.IsError() || result.Val.Type() != types.TYPE_FLOAT || result.Val.String() != test.want {
				t.Fatalf("distance() = %#v, want %s", result, test.want)
			}
		})
	}
}

// TestDistanceSumsSquaresInOrder pins Toast's rounding: each squared delta is
// rounded before it is added, in coordinate order (floatstr(..., 17) on the
// stock WSL Toast oracle).
func TestDistanceSumsSquaresInOrder(t *testing.T) {
	ctx := newTestExecution()
	result := admitTestBuiltin("distance", ctx, []types.Value{
		types.NewList([]types.Value{types.NewFloat(0.1), types.NewFloat(0.2), types.NewFloat(0.3)}),
		types.NewList([]types.Value{types.NewFloat(1.7), types.NewFloat(2.9), types.NewFloat(3.3)}),
	})
	if result.IsError() {
		t.Fatalf("distance() failed: %v", result.Error)
	}
	if got := strconv.FormatFloat(result.Val.Float(), 'f', 17, 64); got != "4.34165866921848131" {
		t.Fatalf("distance() = %s, want 4.34165866921848131", got)
	}
}

// TestMathFuncEdgesMatchToast pins rows observed on the stock WSL Toast oracle
// (issue #1096). want is Toast's value in its 15 significant digits.
func TestMathFuncEdgesMatchToast(t *testing.T) {
	ctx := newTestExecution()
	tests := []struct {
		name    string
		builtin BuiltinFunc
		arg     float64
		want    string
		wantErr types.ErrorCode
	}{
		{name: "sinh overflow", builtin: builtinSinh, arg: 3e300, wantErr: types.E_FLOAT},
		{name: "sinh negative overflow", builtin: builtinSinh, arg: -711, wantErr: types.E_FLOAT},
		{name: "cosh overflow", builtin: builtinCosh, arg: 3e300, wantErr: types.E_FLOAT},
		{name: "cosh just past threshold", builtin: builtinCosh, arg: 710.48, wantErr: types.E_FLOAT},
		{name: "cosh below threshold", builtin: builtinCosh, arg: 710.4, want: "1.66636428328065e+308"},
		{name: "sinh below threshold", builtin: builtinSinh, arg: -710.4, want: "-1.66636428328065e+308"},
		{name: "sinh at 710", builtin: builtinSinh, arg: 710, want: "1.11699738308086e+308"},
		{name: "cosh above Go exp overflow", builtin: builtinCosh, arg: 709.78, want: "8.96411397197258e+307"},
		{name: "exp overflow", builtin: builtinExp, arg: 710, wantErr: types.E_FLOAT},
		{name: "exp smallest subnormal", builtin: builtinExp, arg: -745, want: "4.94065645841247e-324"},
		{name: "exp near smallest normal", builtin: builtinExp, arg: -709, want: "1.21678075062342e-308"},
		{name: "exp underflow to zero", builtin: builtinExp, arg: -746, wantErr: types.E_FLOAT},
		{name: "log subnormal", builtin: builtinLog, arg: 1e-310, want: "-713.801378828154"},
		{name: "log smallest subnormal", builtin: builtinLog, arg: 5e-324, want: "-744.440071921381"},
		{name: "log10 subnormal", builtin: builtinLog10, arg: 1e-310, want: "-310"},
		{name: "log10 smallest subnormal", builtin: builtinLog10, arg: 5e-324, want: "-323.306215343116"},
		{name: "log zero pole", builtin: builtinLog, arg: 0, wantErr: types.E_FLOAT},
		{name: "log negative zero pole", builtin: builtinLog, arg: math.Copysign(0, -1), wantErr: types.E_FLOAT},
		{name: "log negative subnormal domain", builtin: builtinLog, arg: -1e-310, wantErr: types.E_INVARG},
		{name: "log10 negative zero pole", builtin: builtinLog10, arg: math.Copysign(0, -1), wantErr: types.E_FLOAT},
		{name: "sqrt domain", builtin: builtinSqrt, arg: -1e-300, wantErr: types.E_INVARG},
		{name: "asin domain", builtin: builtinAsin, arg: 1.0000000000000002, wantErr: types.E_INVARG},
		{name: "acos domain", builtin: builtinAcos, arg: -1.0000000000000002, wantErr: types.E_INVARG},
		{name: "acosh domain", builtin: builtinAcosh, arg: 0.9999999999999999, wantErr: types.E_INVARG},
		{name: "atanh pole", builtin: builtinAtanh, arg: -1, wantErr: types.E_FLOAT},
		{name: "atanh domain", builtin: builtinAtanh, arg: 1.0000000000000002, wantErr: types.E_INVARG},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result := test.builtin(ctx, []types.Value{types.NewFloat(test.arg)})
			if test.wantErr != types.E_NONE {
				if result.Flow != types.FlowException || result.Error != test.wantErr {
					t.Fatalf("result = flow %v error %v value %v, want %v", result.Flow, result.Error, result.Val, test.wantErr)
				}
				return
			}
			if !result.IsNormal() || result.Val.Type() != types.TYPE_FLOAT {
				t.Fatalf("result = flow %v error %v value %v, want %s", result.Flow, result.Error, result.Val, test.want)
			}
			if got := strconv.FormatFloat(result.Val.Float(), 'g', 15, 64); got != test.want {
				t.Fatalf("result = %s, want %s", got, test.want)
			}
		})
	}
}

// TestMathExpFiniteToTrueOverflow covers the range where Go's amd64 math.Exp
// already returns +Inf although e^x is finite.
func TestMathExpFiniteToTrueOverflow(t *testing.T) {
	for _, x := range []float64{709.5, 709.7, 709.78} {
		if r := mathExp(x); math.IsInf(r, 0) || r < 1e308 {
			t.Errorf("mathExp(%v) = %v, want finite above 1e308", x, r)
		}
	}
}

// On stock WSL Toast only two-argument atan raises E_FLOAT when a nonzero
// y gives a zero angle (#1210). For negative x an underflowing quotient
// gives an angle of pi with the sign of y in both builtins (#2733).
func TestAtanUnderflowMatchesToast(t *testing.T) {
	ctx := newTestExecution()
	tests := []struct {
		name    string
		builtin BuiltinFunc
		y, x    float64
		want    string
		wantErr types.ErrorCode
	}{
		{name: "fuzz input row", builtin: builtinAtan, y: 9.99999999999997e-311, x: 3e300, wantErr: types.E_FLOAT},
		{name: "underflow to zero", builtin: builtinAtan, y: 1e-300, x: 1e300, wantErr: types.E_FLOAT},
		{name: "negative underflow to zero", builtin: builtinAtan, y: -1e-300, x: 1e300, wantErr: types.E_FLOAT},
		{name: "subnormal result", builtin: builtinAtan, y: 1e-300, x: 1e10, want: "9.99999999999997e-311"},
		{name: "zero y", builtin: builtinAtan, y: 0, x: 5, want: "0"},
		{name: "negative x is pi", builtin: builtinAtan, y: 1e-310, x: -1e300, want: "3.14159265358979"},
		{name: "atan below negative axis", builtin: builtinAtan, y: -1e-300, x: -1e300, want: "-3.14159265358979"},
		{name: "atan2 below negative axis", builtin: builtinAtan2, y: -1e-300, x: -1e300, want: "-3.14159265358979"},
		{name: "atan2 above negative axis", builtin: builtinAtan2, y: 1e-300, x: -1e300, want: "3.14159265358979"},
		{name: "atan2 negative zero y", builtin: builtinAtan2, y: math.Copysign(0, -1), x: -1, want: "-3.14159265358979"},
		{name: "atan2 ignores underflow", builtin: builtinAtan2, y: 1e-300, x: 1e300, want: "0"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result := test.builtin(ctx, []types.Value{types.NewFloat(test.y), types.NewFloat(test.x)})
			if test.wantErr != types.E_NONE {
				if result.Flow != types.FlowException || result.Error != test.wantErr {
					t.Fatalf("result = flow %v error %v value %v, want %v", result.Flow, result.Error, result.Val, test.wantErr)
				}
				return
			}
			if !result.IsNormal() || result.Val.Type() != types.TYPE_FLOAT {
				t.Fatalf("result = flow %v error %v value %v, want %s", result.Flow, result.Error, result.Val, test.want)
			}
			if got := strconv.FormatFloat(result.Val.Float(), 'g', 15, 64); got != test.want {
				t.Fatalf("result = %s, want %s", got, test.want)
			}
		})
	}
}

// TestToast281CoordinateAndPrecisionArguments pins ToastStunt 2.8.1:
// distance() needs equally long lists, relative_heading() needs three
// coordinates and ignores the rest, and frandom() rounds to a precision of 0
// to 15 decimal places.
func TestToast281CoordinateAndPrecisionArguments(t *testing.T) {
	ctx := newTestExecution()
	list := func(values ...types.Value) types.Value { return types.NewList(values) }
	one, two, text := types.NewFloat(1), types.NewFloat(2), types.NewStr("x")
	tests := []struct {
		name, builtin string
		args          []types.Value
		want          string
		err           types.ErrorCode
	}{
		{"distance shorter second list", "distance", []types.Value{list(one, two), list(one)}, "", types.E_INVARG},
		{"distance longer second list", "distance", []types.Value{list(one, two), list(one, two, text)}, "", types.E_INVARG},
		{"distance length before type", "distance", []types.Value{list(one, text), list(one)}, "", types.E_INVARG},
		{"distance wrong type", "distance", []types.Value{list(one, two), list(one, text)}, "", types.E_TYPE},
		{"heading too few coordinates", "relative_heading", []types.Value{list(one, one), list(two, two, two)}, "", types.E_INVARG},
		{"heading extra coordinate", "relative_heading", []types.Value{list(one, one, one, text), list(two, two, two)}, "{44, 35}", types.E_NONE},
		{"heading wrong type", "relative_heading", []types.Value{list(one, one, text), list(two, two, two)}, "", types.E_TYPE},
		{"frandom clamps to the bounds", "frandom", []types.Value{types.NewFloat(1.25), types.NewFloat(1.25), types.NewInt(0)}, "1.25", types.E_NONE},
		{"frandom precision below range", "frandom", []types.Value{one, two, types.NewInt(-1)}, "", types.E_INVARG},
		{"frandom precision above range", "frandom", []types.Value{one, two, types.NewInt(16)}, "", types.E_INVARG},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := admitTestBuiltin(test.builtin, ctx, test.args)
			if test.err != types.E_NONE {
				if !got.IsError() || got.Error != test.err {
					t.Fatalf("got %+v, want %v", got, test.err)
				}
				return
			}
			if !got.IsNormal() || got.Val.String() != test.want {
				t.Fatalf("got %+v, want %s", got, test.want)
			}
		})
	}
	for range 200 {
		got := admitTestBuiltin("frandom", ctx, []types.Value{one, two, types.NewInt(2)})
		if !got.IsNormal() || got.Val.Float() != math.Round(got.Val.Float()*100)/100 {
			t.Fatalf("frandom(1.0, 2.0, 2) = %+v, want two decimal places", got)
		}
	}
}
