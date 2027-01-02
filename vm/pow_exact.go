package vm

import "math"

// A binary fraction is an integer divided by a power of two. Remove each
// factor of two from the denominator only when the corresponding square
// root is exact. Use the common integer-exponent path when all roots
// are exact. Leave direct square roots and their reciprocals alone.
func reduceExactPower(base, exponent float64) (float64, float64) {
	x, y := base, exponent
	if y == math.Trunc(y) || math.Abs(y) == 0.5 || math.IsNaN(y) || !(x > 0 && x <= math.MaxFloat64) || x == 1 {
		return base, exponent
	}
	for {
		// A rounded square can equal x even when its exact value differs.
		// Test the fused residual on a normalized mantissa so that even a
		// subnormal input cannot underflow the residual to a false zero.
		m, e := math.Frexp(x)
		if e&1 != 0 {
			m *= 2
			e--
		}
		root := math.Sqrt(m)
		if math.FMA(root, root, -m) != 0 {
			return base, exponent
		}
		x = math.Ldexp(root, e/2)
		y *= 2
		if y == math.Trunc(y) {
			return x, y
		}
	}
}
