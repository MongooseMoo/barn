package builtins

import (
	"math"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestExpRegularDispatch(t *testing.T) {
	for _, x := range []float64{math.Inf(-1), -746, -745, -710, 0, 1, 710, math.Inf(1), math.NaN()} {
		result := builtinExp(nil, []types.Value{types.NewFloat(x)})
		if x == -746 || x == 710 || math.IsInf(x, 1) || math.IsNaN(x) {
			if !result.IsError() || result.Error != types.E_FLOAT {
				t.Errorf("exp(%g) = %v, want E_FLOAT", x, result)
			}
		} else if result.IsError() || result.Val.Float() != mathExp(x) {
			t.Errorf("exp(%g) = %v, want %g", x, result, mathExp(x))
		}
	}
}

func BenchmarkExpRegularDispatch(b *testing.B) {
	for _, base := range []float64{1, -710} {
		b.Run(types.NewFloat(base).String(), func(b *testing.B) {
			for i := 0; b.Loop(); i++ {
				x := base - float64(i%160+1)*0.001
				builtinExp(nil, []types.Value{types.NewFloat(x)})
			}
		})
	}
}
