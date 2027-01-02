package builtins

import (
	"encoding/binary"
	"math"
	"math/big"
	"testing"
)

// The table must be ready without calling any trigonometric function.
// Reconstruct the padded integer independently at higher precision.
func TestTwoOverPiWords(t *testing.T) {
	const fractionBits = 21 * 64
	const prec = fractionBits + 128
	scale := new(big.Float).SetPrec(prec).SetInt64(1)
	scale.SetMantExp(scale, fractionBits)
	n, _ := scale.Quo(scale, halfPiBig(prec)).Int(nil)
	if len(twoOverPiWords) != 1+fractionBits/64 {
		t.Fatalf("got %d words before reduction, want one padding word and 21 fractional words", len(twoOverPiWords))
	}
	digits := n.FillBytes(make([]byte, len(twoOverPiWords)*8))
	for i, got := range twoOverPiWords {
		if want := binary.BigEndian.Uint64(digits[8*i:]); got != want {
			t.Fatalf("word %d = %#016x, want %#016x", i, got, want)
		}
	}
}

// These binary64 inputs lie on either side of multiples of pi/2, close
// enough to need bits from the low product word during normalization.
func TestLargeTrigReductionBound(t *testing.T) {
	for _, tc := range []struct {
		x        float64
		multiple int64
	}{
		{1077460078.6416445, 685932390},
		{1075611926.8074274, 684755820},
	} {
		k, hi, lo, bound, ok := reduceLarge(tc.x)
		if !ok || k&3 != int(tc.multiple&3) {
			t.Fatalf("reduceLarge(%g) = quadrant %d, ok %t", tc.x, k, ok)
		}
		want := new(big.Float).SetPrec(256).Mul(big.NewFloat(float64(tc.multiple)), halfPiBig(256))
		want.Sub(big.NewFloat(tc.x), want)
		got := new(big.Float).SetPrec(256).Add(big.NewFloat(hi), big.NewFloat(lo))
		diff := got.Sub(got, want)
		if diff.Abs(diff).Cmp(big.NewFloat(bound)) > 0 {
			t.Errorf("reduceLarge(%g) error %g exceeds %g", tc.x, diff, bound)
		}
	}
}

func TestLargeTrigEndpoints(t *testing.T) {
	for _, x := range []float64{0x1p30, -1700000001, 0x1p54, math.MaxFloat64, -math.MaxFloat64} {
		s, c := sinCosBig(x, 192)
		wantSin, _ := s.Float64()
		wantCos, _ := c.Float64()
		wantTan, _ := s.Quo(s, c).Float64()
		if got := mathSin(x); got != wantSin {
			t.Errorf("sin(%g) = %g, want %g", x, got, wantSin)
		}
		if got := mathCos(x); got != wantCos {
			t.Errorf("cos(%g) = %g, want %g", x, got, wantCos)
		}
		if got := mathTan(x); got != wantTan {
			t.Errorf("tan(%g) = %g, want %g", x, got, wantTan)
		}
	}
}

// Run with -run '^$' -benchtime=1x in a fresh process for the first batch.
func BenchmarkLargeSineBatch(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		for i := 1; i <= 5; i++ {
			mathSin(1700000000 + float64(i))
		}
	}
}
