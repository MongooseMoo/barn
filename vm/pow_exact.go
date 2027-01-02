package vm

import "math"

// A binary fraction is an integer divided by a power of two. Remove each
// factor of two from the denominator only when the corresponding square
// root is exact. Thus an exact power uses integer multiplication instead
// of exp(log(x)*fraction), without snapping nearby values to integers.
func exactRootPower(x, y float64) (float64, bool) {
	if !(x > 0 && x <= math.MaxFloat64) || x == 1 || y == math.Trunc(y) || math.IsNaN(y) {
		return 0, false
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
			return 0, false
		}
		x = math.Ldexp(root, e/2)
		y *= 2
		if y == math.Trunc(y) {
			return math.Pow(x, y), true
		}
	}
}
