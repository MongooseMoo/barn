package builtins

import (
	"math"
	"math/bits"
)

// Argument reduction for |x| >= 2^30, where pi/2 in four float64 terms is no
// longer enough (Payne and Hanek's method, written from its description):
// x = m 2^e with m a 53-bit integer, and x (2/pi) mod 4 needs only the bits
// of 2/pi from position e - 1 on, because earlier bits contribute multiples
// of 4. Multiplying m by a 192-bit window of those bits gives the quadrant
// and 190 fraction bits. The omitted tail contributes less than
// 2^53 2^-190 = 2^-137.

// twoOverPiWords holds the bits of 2/pi after the binary point, most
// significant first, behind one zero word (so a window may start before the
// binary point for x < 2^54). TestTwoOverPiWords checks floor(2^1344 * 2/pi).
// The last window ends before bit 64 + 971 + 192 for binary64.
var twoOverPiWords = [...]uint64{
	0,
	0xa2f9836e4e441529, 0xfc2757d1f534ddc0, 0xdb6295993c439041,
	0xfe5163abdebbc561, 0xb7246e3a424dd2e0, 0x06492eea09d1921c,
	0xfe1deb1cb129a73e, 0xe88235f52ebb4484, 0xe99c7026b45f7e41,
	0x3991d639835339f4, 0x9c845f8bbdf9283b, 0x1ff897ffde05980f,
	0xef2f118b5a0a6d1f, 0x6d367ecf27cb09b7, 0x4f463f669e5fea2d,
	0x7527bac7ebe5f17b, 0x3d0739f78a5292ea, 0x6bfb5fb11f8d5d08,
	0x56033046fc7b6bab, 0xf0cfbc209af4361d, 0xa9e391615ee61b08,
}

// twoOverPiWindow returns the 192 bits of the padded bit string from bit
// index idx (bit 0 is the most significant bit of word 0).
func twoOverPiWindow(idx int) (w0, w1, w2 uint64) {
	q, s := idx/64, uint(idx%64)
	w := &twoOverPiWords
	get := func(j int) uint64 {
		v := w[q+j] << s
		if s > 0 {
			v |= w[q+j+1] >> (64 - s)
		}
		return v
	}
	return get(0), get(1), get(2)
}

// reduceLarge writes x = k pi/2 + (rh + rl) for 2^30 <= |x| < 2^1024 and
// returns the reduction's absolute error bound. If the fractional part is
// too close to zero, ok is false and the caller uses math/big.
func reduceLarge(x float64) (k int, rh, rl, err float64, ok bool) {
	ax := math.Abs(x)
	fr, ex := math.Frexp(ax)
	m := uint64(fr * (1 << 53)) // exact
	e := ex - 53                // ax = m 2^e
	// Bit k of 2/pi (k >= 1) has weight 2^-k and is bit index k + 63 in the
	// padded string; the window starts at k = e - 1.
	w0, w1, w2 := twoOverPiWindow(e - 1 + 63)
	h2, l2 := bits.Mul64(m, w2)
	h1, l1 := bits.Mul64(m, w1)
	_, l0 := bits.Mul64(m, w0) // the high half weighs 2^192 and up: a multiple of 4
	z0 := l2
	z1, c := bits.Add64(h2, l1, 0)
	z2, _ := bits.Add64(h1, l0, c) // the carry out also weighs 2^192
	// m W 2^(e - (e-1) - 191) = (z2:z1:z0) 2^-190 mod 4: bits 190-191 are the
	// quadrant and the low 190 bits the fraction, shifted here to 192 bits.
	q := int(z2 >> 62)
	z2 = z2<<2 | z1>>62
	z1 = z1<<2 | z0>>62
	z0 <<= 2
	neg := false
	if z2>>63 != 0 { // fraction >= 1/2: take k + 1 and the fraction f - 1
		q++
		neg = true
		var b uint64
		z0, b = bits.Sub64(0, z0, 0)
		z1, b = bits.Sub64(0, z1, b)
		z2, _ = bits.Sub64(0, z2, b)
	}
	// Keep at least 99 bits of relative precision: |f| >= 2^-38.
	if z2 == 0 {
		return 0, 0, 0, 0, false
	}
	shift := bits.LeadingZeros64(z2)
	if shift > 37 {
		return 0, 0, 0, 0, false
	}
	if shift > 0 {
		z2 = z2<<shift | z1>>(64-shift)
		z1 = z1<<shift | z0>>(64-shift)
	}
	// f = z2 2^-(64+shift) + z1 2^-(128+shift); split z2 = hi53 2^11 + r11.
	fh := math.Ldexp(float64(z2>>11), 11-64-shift)
	fl := math.Ldexp(float64(z2&0x7ff), -64-shift) + math.Ldexp(float64(z1), -128-shift)
	fh, fl = fastTwoSum(fh, fl)
	// r = f pi/2.
	rh, e1 := twoProd(fh, halfPiDD[0])
	rl = e1 + (fh*halfPiDD[1] + fl*halfPiDD[0])
	rh, rl = fastTwoSum(rh, rl)
	if neg {
		rh, rl = -rh, -rl
	}
	if x < 0 {
		q, rh, rl = -q, -rh, -rl
	}
	// The window's truncation times pi/2 is below 2^-136. The remaining
	// error scales with the normalized fraction and its product with pi/2.
	return q, rh, rl, 0x1p-136 + 0x1p-102*math.Abs(rh), true
}
