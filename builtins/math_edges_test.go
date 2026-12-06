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

func TestDistanceExtremeFiniteCoordinates(t *testing.T) {
	ctx := newTestExecution()
	zero := types.NewList([]types.Value{types.NewInt(0), types.NewInt(0)})
	tests := []struct {
		name    string
		left    types.Value
		right   types.Value
		want    float64
		wantErr types.ErrorCode
	}{
		{"large finite norm", zero, types.NewList([]types.Value{types.NewFloat(3e200), types.NewFloat(4e200)}), 5e200, types.E_NONE},
		{"small finite norm", zero, types.NewList([]types.Value{types.NewFloat(1e-200), types.NewInt(0)}), 1e-200, types.E_NONE},
		{"subnormal norm", types.NewList([]types.Value{types.NewInt(0), types.NewInt(0), types.NewInt(0), types.NewInt(0)}),
			types.NewList([]types.Value{types.NewFloat(math.SmallestNonzeroFloat64), types.NewFloat(math.SmallestNonzeroFloat64),
				types.NewFloat(math.SmallestNonzeroFloat64), types.NewFloat(math.SmallestNonzeroFloat64)}),
			2 * math.SmallestNonzeroFloat64, types.E_NONE},
		{"norm overflow", zero, types.NewList([]types.Value{types.NewFloat(math.MaxFloat64), types.NewFloat(math.MaxFloat64)}), 0, types.E_FLOAT},
		{"coordinate difference overflow", types.NewList([]types.Value{types.NewFloat(-math.MaxFloat64)}), types.NewList([]types.Value{types.NewFloat(math.MaxFloat64)}), 0, types.E_FLOAT},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result := admitTestBuiltin("distance", ctx, []types.Value{test.left, test.right})
			if result.Error != test.wantErr {
				t.Fatalf("distance() = %#v, want error %v", result, test.wantErr)
			}
			if !result.IsError() {
				if got := result.Val.Float(); !(math.Abs(got/test.want-1) <= 1e-15) {
					t.Fatalf("distance() = %v, want %v", got, test.want)
				}
			}
		})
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

// TestAtanUnderflowMatchesToast pins two-argument atan() rows observed on the
// stock WSL Toast oracle (issue #1210): a nonzero y whose quotient underflows to
// zero raises E_FLOAT, while subnormal results, a zero y and atan2() do not.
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
