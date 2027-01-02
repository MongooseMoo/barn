package builtins

import (
	"math"
	"math/big"
)

// FloatPower computes the floating-point ^ operation for both VM dispatch
// paths. Repeated squaring amplifies early rounding errors with the exponent.
// Keep log, product and exponential tails until the final rounding instead.
//
// For |n| >= 35 a non-power-of-two base cannot yield a binary64 value or
// midpoint: the odd part of its significand raised to 35 is at least 3^35,
// more than 54 bits. A negative power has an odd denominator. This also
// ensures the adaptive rounding test can decide. Leave small powers and
// exact binary scaling to math.Pow.
func FloatPower(x, n float64) float64 {
	a := math.Abs(x)
	if math.Abs(n) < 35 || n != math.Trunc(n) || math.IsInf(n, 0) || !(a > 0 && a <= math.MaxFloat64) {
		return math.Pow(x, n)
	}
	if m, _ := math.Frexp(a); m == 0.5 {
		return math.Pow(x, n)
	}
	v := integerPowerMagnitude(a, n)
	if x < 0 && math.Mod(n, 2) != 0 {
		return -v
	}
	return v
}

func integerPowerMagnitude(x, n float64) float64 {
	h, l, err := logDD(x)
	p, pe := twoProd(n, h)
	if p > 709.79 {
		return math.Inf(1)
	}
	if p < -745.2 {
		return 0
	}
	p, tail := fastTwoSum(p, pe+n*l)
	hi, lo, m := expDD(p)
	// |tail| <= 2^-44, so exp(tail) = 1 + tail to within 2^-87.
	// Allow for the amplified logarithm error and the exponential bound.
	lo += hi * tail
	bound := hi * (2*math.Abs(n)*err + 0x1p-69)
	if r, ok := zivRound(hi, lo, bound); ok && m >= -1021 {
		return math.Ldexp(r, m)
	}
	// |n log(x)| < 746, so 16 guard bits cover error amplification.
	return zivBig(func(prec uint) *big.Float {
		y := logBig(x, prec+16)
		return expBig(y.Mul(y, big.NewFloat(n)), prec+16)
	})
}
