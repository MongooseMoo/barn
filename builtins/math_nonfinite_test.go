package builtins

import (
	"math"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// ToastStunt 2.8.1 on x86-64 gave every result here. NaN and infinite floats
// reach MOO code from parse_json("\"nan|float\"", "embedded-types").
func TestToastNonFiniteArguments(t *testing.T) {
	const fl, inv = "E_FLOAT", "E_INVARG"
	values := []types.Value{
		types.NewFloat(math.Inf(1)), types.NewFloat(math.Inf(-1)),
		types.NewFloat(math.NaN()), types.NewFloat(math.Copysign(math.NaN(), -1)), types.NewFloat(2),
	}
	show := func(result types.Result) string {
		if result.IsError() {
			return result.Error.String()
		}
		return result.Val.String()
	}
	for _, test := range []struct {
		name string
		want [4]string // for inf, -inf, nan, -nan
	}{
		{"sin", [4]string{fl, fl, fl, fl}},
		{"cos", [4]string{fl, fl, fl, fl}},
		{"tan", [4]string{fl, fl, fl, fl}},
		{"asin", [4]string{inv, inv, fl, fl}},
		{"acos", [4]string{inv, inv, fl, fl}},
		{"atan", [4]string{"1.5707963267949", "-1.5707963267949", fl, fl}},
		{"sinh", [4]string{fl, fl, fl, fl}},
		{"cosh", [4]string{fl, fl, fl, fl}},
		{"tanh", [4]string{"1.0", "-1.0", fl, fl}},
		{"asinh", [4]string{fl, fl, fl, fl}},
		{"acosh", [4]string{fl, inv, fl, fl}},
		{"atanh", [4]string{inv, inv, fl, fl}},
		{"log", [4]string{fl, inv, fl, fl}},
		{"log10", [4]string{fl, inv, fl, fl}},
		{"sqrt", [4]string{fl, inv, fl, fl}},
		{"cbrt", [4]string{fl, fl, fl, fl}},
		{"exp", [4]string{fl, "0.0", fl, fl}},
		{"ceil", [4]string{fl, fl, fl, fl}},
		{"floor", [4]string{fl, fl, fl, fl}},
		{"trunc", [4]string{fl, fl, fl, fl}},
		{"toint", [4]string{fl, fl, fl, fl}},
		{"toobj", [4]string{fl, fl, fl, fl}},
	} {
		for i, want := range test.want {
			result := admitTestBuiltin(test.name, newTestExecution(), []types.Value{values[i]})
			got := show(result)
			if result.Val.Type() == types.TYPE_FLOAT && !result.IsError() {
				got = types.NewFloat(result.Val.Float()).String()
			}
			if got != want {
				t.Errorf("%s(%s) = %s, want %s", test.name, values[i], got, want)
			}
		}
	}

	for i, want := range []string{"inf", "-inf", "nan", "-nan"} {
		for _, args := range [][]types.Value{{values[i], types.NewInt(2)}, {values[i], types.NewInt(2), types.NewInt(1)}} {
			if got := admitTestBuiltin("floatstr", newTestExecution(), args); !got.IsNormal() || got.Val.Str() != want {
				t.Errorf("floatstr%v = %+v, want %s", args, got, want)
			}
		}
	}

	const nan, neg = "nan.0", "-nan.0"
	for _, test := range []struct {
		name string
		want [5][5]string // rows are the first argument, columns the second
	}{
		{"atan2", [5][5]string{
			{"0.785398163397448", "2.35619449019234", nan, neg, "1.5707963267949"},
			{"-0.785398163397448", "-2.35619449019234", nan, neg, "-1.5707963267949"},
			{nan, nan, nan, neg, nan},
			{neg, neg, nan, neg, neg},
			{"0.0", "3.14159265358979", nan, neg, "0.785398163397448"},
		}},
		{"frandom", [5][5]string{
			{neg, neg, nan, neg, neg},
			{neg, neg, nan, neg, neg},
			{nan, nan, nan, neg, nan},
			{neg, neg, nan, neg, neg},
			{"inf.0", "-inf.0", nan, neg, "2.0"},
		}},
	} {
		for i, row := range test.want {
			for j, want := range row {
				calls := [][]types.Value{{values[i], values[j]}}
				if test.name == "frandom" {
					calls = append(calls, []types.Value{values[i], values[j], types.NewInt(2)})
				}
				for _, args := range calls {
					if got := show(admitTestBuiltin(test.name, newTestExecution(), args)); got != want {
						t.Errorf("%s%v = %s, want %s", test.name, args, got, want)
					}
				}
			}
		}
	}
}

// Toast converts the heading to a C int, which for NaN is the lowest one.
func TestRelativeHeadingNaN(t *testing.T) {
	zero, nan := types.NewFloat(0), types.NewFloat(math.NaN())
	origin := types.NewList([]types.Value{zero, zero, zero})
	result := builtinRelativeHeading(newTestExecution(), []types.Value{origin, types.NewList([]types.Value{nan, zero, zero})})
	if want := "{-2147483648, -2147483648}"; !result.IsNormal() || result.Val.String() != want {
		t.Fatalf("relative_heading = %+v, want %s", result, want)
	}
}

// Toast's noise cells are 32-bit ints, so a point past their range is far
// from the cell it is measured against.
func TestSimplexNoisePastIntRange(t *testing.T) {
	half := types.NewFloat(0.5)
	for _, test := range []struct {
		point []types.Value
		want  string
	}{
		{[]types.Value{types.NewFloat(2147483648)}, "1.11897728166149e+87"},
		{[]types.Value{types.NewFloat(-2147483648.5)}, "-1.6163005187226e+87"},
		{[]types.Value{types.NewFloat(1e10)}, "1.29586400340709e+91"},
		{[]types.Value{types.NewFloat(1e30)}, "2.25e+270"},
		{[]types.Value{types.NewFloat(1e60)}, "inf.0"},
		{[]types.Value{types.NewFloat(1e10), half}, "0.0"},
		{[]types.Value{types.NewFloat(1e10), half, half}, "0.0"},
		{[]types.Value{types.NewFloat(1e10), half, half, half}, "0.0"},
	} {
		result := admitTestBuiltin("simplex_noise", newTestExecution(), []types.Value{types.NewList(test.point)})
		if !result.IsNormal() || result.Val.String() != test.want {
			t.Errorf("simplex_noise(%v) = %+v, want %s", test.point, result, test.want)
		}
	}
}
