package vm

import (
	"math"
	"math/big"
	"strconv"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestPowersNearOne(t *testing.T) {
	// Independent reference by repeated squaring. Even the largest exponent
	// here can amplify the rounding errors by at most 63 bits.
	for _, x := range []float64{1 + 0x1p-52, 1 - 0x1p-53, 1 + 0x1p-24, 1 - 0x1p-16, -(1 + 0x1p-52)} {
		for _, n := range []int64{1<<16 + 1, 1 << 24, 1<<52 - 1, 1 << 52, 1 << 53, -1 << 52, -1 << 53, 1 << 61, -1 << 61} {
			if math.Abs((math.Abs(x)-1)*float64(n)) > 710 {
				continue
			}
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
			expr := "(" + strconv.FormatFloat(x, 'g', -1, 64) + ") ^ (" + strconv.FormatInt(n, 10) + ")"
			r := runBytecodeExpr(t, expr)
			if r.Flow != types.FlowReturn || r.Val.Type() != types.TYPE_FLOAT || r.Val.Float() != want {
				t.Errorf("%s = %v (%v), want %.17g", expr, r.Val, r.Error, want)
			}
		}
	}
}
