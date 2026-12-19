package builtins

import (
	"math"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// Toast generates a float value with yajl_gen_double, which refuses NaN and
// the infinities (yajl_gen_invalid_number), and bf_generate_json turns any
// generator failure into E_INVARG. A float map key is value_to_literal text
// (json.cc generate_key), so an infinite key is "inf.0" in both modes. The
// pinned Toast oracle gave these results for SQLite's 1e999 (#1144).
func TestGenerateJSONNonFiniteFloats(t *testing.T) {
	ctx := newTestExecution()
	inf, negInf := types.NewFloat(math.Inf(1)), types.NewFloat(math.Inf(-1))
	for _, tc := range []struct {
		name string
		args []types.Value
		want string
		code types.ErrorCode
	}{
		{"value", []types.Value{types.NewList([]types.Value{types.NewList([]types.Value{inf})})}, "", types.E_INVARG},
		{"embedded value", []types.Value{negInf, types.NewStr("embedded-types")}, "", types.E_INVARG},
		{"key", []types.Value{types.NewMap([][2]types.Value{{inf, types.NewInt(1)}})}, `{"inf.0":1}`, types.E_NONE},
		{"embedded key", []types.Value{types.NewMap([][2]types.Value{{inf, types.NewInt(1)}}), types.NewStr("embedded-types")},
			`{"inf.0|float":1}`, types.E_NONE},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := builtinGenerateJson(ctx, tc.args)
			if tc.code != types.E_NONE {
				if result.Error != tc.code {
					t.Fatalf("generate_json = %+v, want %s", result, tc.code)
				}
				return
			}
			if !result.IsNormal() || result.Val.Str() != tc.want {
				t.Fatalf("generate_json = %+v, want %s", result, tc.want)
			}
		})
	}
}
