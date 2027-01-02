package builtins

import (
	"math"
	"math/big"
)

// mathExp returns e^x correctly rounded to the nearest float64 (ties to even),
// including subnormal results, overflow to +Inf and underflow to 0.
//
// Toast's exp is the host C library's. A correctly rounded exp agrees with the
// WSL oracle's (glibc 2.36) in the 15 displayed digits on all but 2 of a
// 27,732-argument sweep (agent-notes/fix-exp-displayed-digits.md); the
// remaining differences are rounding errors of that library's exp.
//
// The method is written from the mathematics, not from any C library:
//
//   - Argument reduction: x = (64m + j) ln2/64 + r with k = 64m + j the nearest
//     integer to 64x/ln2, so e^x = 2^m * 2^(j/64) * e^r with |r| <= ln2/128.
//     ln2/64 is split into a float64 hi part and a float64 lo part; x - k*hi is
//     exact in one fused multiply-add (the true difference is a multiple of
//     2^-60 below 2^-7 in magnitude, so it fits in 53 bits), and k*lo is
//     carried as a double-double.
//   - 2^(j/64) is a double-double table computed once with math/big
//     (initMathTables, math_cr.go).
//   - e^r - 1 is its Taylor series to degree 8 (truncation below 2^-86), with
//     the r and r^2/2 terms kept exactly by error-free transformations
//     (two-sum, and a two-product by fused multiply-add) and the r^3.. terms
//     in float64.
//   - The result's relative error is below 2^-75. When the float64 rounding of
//     the result is the same at both ends of a +-2^-70 interval it is the
//     correctly rounded value (Ziv's rounding test). If the interval crosses a
//     rounding boundary, expSlow decides the rounding with math/big.
func mathExp(x float64) float64 {
	switch {
	case x != x:
		return x
	case x > 709.79: // e^709.79 is past math.MaxFloat64
		return math.Inf(1)
	case x < -745.2: // e^-745.2 is below 2^-1075, half the smallest subnormal
		return 0
	}
	if r, ok := expFast(x); ok {
		return r
	}
	hi, lo, m := expDD(x)
	if r, ok := roundExp(hi, lo, 0x1p-70*hi, m); ok {
		return r
	}
	return expSlow(x)
}

// expDD returns e^x as (hi + lo) * 2^m before rounding or scaling.
func expDD(x float64) (hi, lo float64, m int) {
	const invLn2N = expTableSize / math.Ln2
	kf := math.RoundToEven(x * invLn2N)
	k := int(kf)
	j := k & (expTableSize - 1)
	m = k >> 6 // floor(k/64)

	// r = x - k*ln2/64 as rh + rl.
	r0 := math.FMA(-kf, expLn2NHi, x)
	p, pe := twoProd(kf, expLn2NLo)
	rh, rl := twoSum(r0, -p)
	rh, rl = fastTwoSum(rh, rl-pe)

	// e^r - 1 = q as qh + ql.
	sq, sqe := twoProd(rh, rh)
	tail := float64(rh*sq) * (1.0/6 + rh*(1.0/24+rh*(1.0/120+rh*(1.0/720+rh*(1.0/5040+rh*(1.0/40320))))))
	s, se := twoSum(0.5*sq, tail)
	qh, qe := twoSum(rh, s)
	ql := qe + se + 0.5*sqe + rl + float64(rl*rh)

	// 2^(j/64) * (1 + q) as hi + lo.
	th, tl := expTable[j][0], expTable[j][1]
	a, ae := twoProd(th, qh)
	hi, e1 := twoSum(th, a)
	lo = e1 + ae + float64(th*ql) + tl + float64(tl*qh)
	return hi, lo, m
}

// roundExp rounds (hi + lo ± err) * 2^m only when the interval determines
// a unique result. Both approximations have hi near [1, 2) and |lo| < 2^-14.
func roundExp(hi, lo, err float64, m int) (float64, bool) {
	if m <= -1022 {
		// Subnormals and the first normal binade share a 2^-1074 step.
		// Scale both parts exactly into these units. The rounded sum may
		// hit a half-integer, so recover the residual before deciding.
		scale := math.Float64frombits(uint64(m+1074+1023) << 52)
		h, l := hi*scale, lo*scale
		n := math.RoundToEven(h + l)
		d := (h - n) + l
		// |d| <= 1 up to rounding. h-n is exact by Sterbenz when n >= 2,
		// trivial for n == 0 and at most 2^-53 off for n == 1. Allow
		// 2^-50 for both operations and the comparison around ±1/2.
		if math.Abs(math.Abs(d)-0.5) <= err*scale+0x1p-50 {
			return 0, false
		}
		return math.Float64frombits(uint64(n + math.RoundToEven(d))), true
	}
	res, ok := zivRound(hi, lo, err)
	if m > 1023 {
		return res * 2 * math.Float64frombits(uint64(m-1+1023)<<52), ok
	}
	return res * math.Float64frombits(uint64(m+1023)<<52), ok
}

const expTableSize = 64

var (
	// expTable[j] is 2^(j/64) as a double-double: the nearest float64 and the
	// nearest float64 to the remainder (initMathTables).
	expTable [expTableSize][2]float64
	// expLn2NHi + expLn2NLo is ln2/64 to about 2^-113 relative.
	expLn2NHi, expLn2NLo float64
)

// expSlow returns e^x correctly rounded with math/big (zivBig).
func expSlow(x float64) float64 {
	if x == 0 {
		return 1
	}
	return zivBig(func(prec uint) *big.Float { return expBig(new(big.Float).SetFloat64(x), prec) })
}
