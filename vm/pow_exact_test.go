package vm

import (
	"math"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestExactDyadicPowers(t *testing.T) {
	for expr, want := range map[string]float64{
		"4096.0 ^ 0.25":  8,
		"6561.0 ^ 0.75":  729,
		"6561.0 ^ 0.125": 3,
		"0.0625 ^ 0.75":  0.125,
		"4096.0 ^ -0.25": 0.125,
		"81.0 ^ 1.25":    243,
	} {
		r := runBytecodeExpr(t, expr)
		if r.Flow != types.FlowReturn || r.Val.Type() != types.TYPE_FLOAT || r.Val.Float() != want {
			t.Errorf("%s = %v (%v), want %g", expr, r.Val, r.Error, want)
		}
	}
	for expr, want := range map[string]int64{
		"toint(4095.0 ^ 0.25)": 7,
		"toint(6560.0 ^ 0.75)": 728,
		"toint(4096.0 ^ 0.25)": 8,
		"toint(6561.0 ^ 0.75)": 729,
	} {
		requireInt(t, runBytecodeExpr(t, expr), want)
	}
}

func TestDyadicPowerNeighbors(t *testing.T) {
	for n := 2.0; n <= 100; n++ {
		fourth := n * n * n * n
		for _, dir := range []float64{0, math.Inf(1)} {
			x := math.Nextafter(fourth, dir)
			if base, exp := reduceExactPower(x, 0.25); base != x || exp != 0.25 {
				t.Errorf("accepted inexact fourth root of %g", x)
			}
		}
	}
}
