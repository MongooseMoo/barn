package vm

import (
	"math"
	"math/big"
	"strconv"
	"testing"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/types"
)

// Use independent 256-bit repeated squaring. The exponent can amplify
// the rounding errors by at most 63 bits over this range.
func referenceIntegerPower(x float64, n int64) float64 {
	p := new(big.Float).SetPrec(256).SetFloat64(x)
	v := new(big.Float).SetPrec(256).SetInt64(1)
	for i := int64(math.Abs(float64(n))); i != 0; i >>= 1 {
		if i&1 != 0 {
			v.Mul(v, p)
		}
		p.Mul(p, p)
	}
	if n < 0 {
		v.Quo(big.NewFloat(1), v)
	}
	want, _ := v.Float64()
	return want
}

func TestIntegerPowerRounding(t *testing.T) {
	// Approach one at every binary scale. Increase the exponent in step
	// so the results span normal, subnormal and out-of-range magnitudes.
	for k := 0; k <= 53; k++ {
		for _, offset := range []float64{-0.75, -0.5, 0.5, 0.75, 1.25} {
			x := 1 + math.Ldexp(offset, -k)
			for _, scale := range []int64{1, 7, 35, 127, 709, 735, 745} {
				n := scale << k
				for _, exponent := range []int64{n, -n, n + 1, -n - 1} {
					if exponent > -35 && exponent < 35 {
						continue
					}
					got := builtins.FloatPower(-x, float64(exponent))
					want := referenceIntegerPower(-x, exponent)
					if math.Float64bits(got) != math.Float64bits(want) {
						t.Fatalf("(%g) ^ %g = %x, want %x", -x, float64(exponent), got, want)
					}
				}
			}
		}
	}
}

func TestPowersNearOne(t *testing.T) {
	for _, x := range []float64{1 + 0x1p-52, 1 - 0x1p-53, 1 + 0x1p-24, 1 - 0x1p-16, -(1 + 0x1p-52), 1.5, -0.75} {
		for _, n := range []int64{35, -35, -1800, 2551, 1<<16 + 1, 1 << 24, 1<<52 - 1, 1 << 52, 1 << 53, -1 << 52, -1 << 53, 1 << 61, -1 << 61} {
			// Include subnormal results but exclude overflow and zero underflow.
			if z := math.Log(math.Abs(x)) * float64(n); z < -745 || z > 709 {
				continue
			}
			want := referenceIntegerPower(x, n)
			expr := "(" + strconv.FormatFloat(x, 'g', -1, 64) + ") ^ (" + strconv.FormatInt(n, 10) + ")"
			r := runBytecodeExpr(t, expr)
			if r.Flow != types.FlowReturn || r.Val.Type() != types.TYPE_FLOAT || r.Val.Float() != want {
				t.Errorf("%s = %v (%v), want %.17g", expr, r.Val, r.Error, want)
			}
		}
	}
}
