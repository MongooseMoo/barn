package vm

import (
	"math"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestSubnormalPowers(t *testing.T) {
	// Compare ratios so even the smallest normal answers carry all their digits.
	for expr, want := range map[string]float64{
		"1e-320 ^ 0.1":         9.99998886712687e-33,
		"1e-323 ^ 0.9":         1.97393654386212e-291,
		"5e-324 ^ (1.0 / 3.0)": 1.7031839360032837e-108,
		"5e-324 ^ -0.5":        0x1p537,
		"1e-320 ^ 1.0":         1e-320,
	} {
		r := runBytecodeExpr(t, expr)
		if r.Flow != types.FlowReturn || r.Val.Type() != types.TYPE_FLOAT || !(math.Abs(r.Val.Float()/want-1) < 2e-15) {
			t.Errorf("%s = %v (%v), want %g", expr, r.Val, r.Error, want)
		}
	}
	for _, expr := range []string{"1e-320 ^ -1.1", "1e-320 ^ 1.1", "(-1e-320) ^ 0.25"} {
		requireError(t, runBytecodeExpr(t, expr), types.E_FLOAT)
	}
}
