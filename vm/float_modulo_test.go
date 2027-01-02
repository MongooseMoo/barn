package vm

import (
	"math"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// ToastStunt 2.8.1 on x86-64 gave every result here.
func TestFloatModuloNonFinite(t *testing.T) {
	inf, nan := math.Inf(1), math.NaN()
	values := []float64{inf, -inf, nan, math.Copysign(nan, -1), 2}
	const pos, neg = "nan.0", "-nan.0"
	for i, row := range [5][5]string{
		{neg, neg, pos, neg, neg},
		{neg, neg, pos, neg, neg},
		{pos, pos, pos, pos, pos},
		{neg, neg, neg, neg, neg},
		{neg, neg, pos, neg, "0.0"},
	} {
		for j, want := range row {
			if got := types.NewFloat(floatModulo(values[i], values[j])).String(); got != want {
				t.Errorf("%v %% %v = %s, want %s", values[i], values[j], got, want)
			}
		}
	}
	if got := types.NewFloat(floatModulo(1e308, 1.7e308)).String(); got != neg {
		t.Errorf("1e308 %% 1.7e308 = %s, want %s", got, neg)
	}
	if got := floatModulo(-7, 3); got != 2 {
		t.Errorf("-7.0 %% 3.0 = %v, want 2", got)
	}
}
