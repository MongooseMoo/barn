package vm

import (
	"math"
	"testing"

	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// requirePromoteFloat asserts the result is a FloatValue with the given value.
func requirePromoteFloat(t *testing.T, result types.Result, want float64) {
	t.Helper()
	if result.Flow != types.FlowReturn && result.Flow != types.FlowNormal {
		t.Fatalf("flow = %v, want float %v (error %s, val %v)", result.Flow, want, result.Error, result.Val)
	}
	if result.Val.Type() != types.TYPE_FLOAT {
		t.Fatalf("value = %v, want float %v", result.Val, want)
	}
	if result.Val.Float() != want {
		t.Fatalf("value = %v, want %v", result.Val.Float(), want)
	}
}

// strictCtx returns a default (strict) task context.
func strictCtx() *task.Context {
	return task.NewContext()
}

// promoteCtx returns a task context with PromoteNumbers enabled.
func promoteCtx() *task.Context {
	ctx := task.NewContext()
	ctx.RuntimeOptions = config.Options{OutboundNetwork: true, PromoteNumbers: true}
	return ctx
}

// --- STRICT MODE: mixed int/float must behave exactly as today ---

func TestPromoteNumbers_StrictArithmeticIsETYPE(t *testing.T) {
	exprs := []string{
		"1 + 2.0",
		"3.0 + 1",
		"2.0 - 1",
		"1 - 2.0",
		"2 * 3.0",
		"3.0 * 2",
		"7 / 2.0",
		"7.0 / 2",
		"5 % 2.0",
		"5.0 % 2",
		"2 ^ 1.5",
	}
	for _, expr := range exprs {
		t.Run(expr, func(t *testing.T) {
			result := runBytecodeProgram(t, "return "+expr+";", nil, strictCtx())
			requireError(t, result, types.E_TYPE)
		})
	}
}

func TestPromoteNumbers_StrictCompareIsETYPE(t *testing.T) {
	exprs := []string{
		"1.0 < 2",
		"2 < 1.0",
		"1 <= 1.0",
		"1.0 > 0",
		"1 >= 1.0",
	}
	for _, expr := range exprs {
		t.Run(expr, func(t *testing.T) {
			result := runBytecodeProgram(t, "return "+expr+";", nil, strictCtx())
			requireError(t, result, types.E_TYPE)
		})
	}
}

func TestPromoteNumbers_StrictEqualityIsZero(t *testing.T) {
	// Under strict, 1 == 1.0 is false (different types), 1 != 1.0 is true.
	result := runBytecodeProgram(t, "return 1 == 1.0;", nil, strictCtx())
	requireInt(t, result, 0)

	result = runBytecodeProgram(t, "return 1 != 1.0;", nil, strictCtx())
	requireInt(t, result, 1)
}

func TestPromoteNumbers_StrictPureIntFloatUnchanged(t *testing.T) {
	// Pure int and pure float ops are unaffected by strict mode.
	requireInt(t, runBytecodeProgram(t, "return 1 + 2;", nil, strictCtx()), 3)
	requirePromoteFloat(t, runBytecodeProgram(t, "return 1.0 + 2.0;", nil, strictCtx()), 3.0)
	requireInt(t, runBytecodeProgram(t, "return 7 / 2;", nil, strictCtx()), 3)
}

// --- PROMOTE MODE: mixed int/float auto-promote to float ---

func TestPromoteNumbers_PromoteAdd(t *testing.T) {
	requirePromoteFloat(t, runBytecodeProgram(t, "return 1 + 2.0;", nil, promoteCtx()), 3.0)
	requirePromoteFloat(t, runBytecodeProgram(t, "return 3.0 + 1;", nil, promoteCtx()), 4.0)
}

func TestPromoteNumbers_PromoteSub(t *testing.T) {
	requirePromoteFloat(t, runBytecodeProgram(t, "return 2.0 - 1;", nil, promoteCtx()), 1.0)
	requirePromoteFloat(t, runBytecodeProgram(t, "return 5 - 1.5;", nil, promoteCtx()), 3.5)
}

func TestPromoteNumbers_PromoteMul(t *testing.T) {
	requirePromoteFloat(t, runBytecodeProgram(t, "return 2 * 3.0;", nil, promoteCtx()), 6.0)
	requirePromoteFloat(t, runBytecodeProgram(t, "return 3.0 * 2;", nil, promoteCtx()), 6.0)
}

func TestPromoteNumbers_PromoteDiv(t *testing.T) {
	// Pure int/int stays int even in promote mode.
	requireInt(t, runBytecodeProgram(t, "return 7 / 2;", nil, promoteCtx()), 3)
	requirePromoteFloat(t, runBytecodeProgram(t, "return 7 / 2.0;", nil, promoteCtx()), 3.5)
	requirePromoteFloat(t, runBytecodeProgram(t, "return 7.0 / 2;", nil, promoteCtx()), 3.5)
}

func TestPromoteNumbers_PromoteMod(t *testing.T) {
	requirePromoteFloat(t, runBytecodeProgram(t, "return 5 % 2.0;", nil, promoteCtx()), 1.0)
	requirePromoteFloat(t, runBytecodeProgram(t, "return 5.0 % 2;", nil, promoteCtx()), 1.0)
}

func TestPromoteNumbers_ModuloRoundsLikeFloatModulo(t *testing.T) {
	for _, tc := range []struct {
		code string
		want float64
	}{
		{"return -1.0e-300 % 1;", 0},
		{"return 2 % -1.0;", math.Copysign(0, -1)},
	} {
		t.Run(tc.code, func(t *testing.T) {
			result := runBytecodeProgram(t, tc.code, nil, promoteCtx())
			requirePromoteFloat(t, result, tc.want)
			if math.Signbit(result.Val.Float()) != math.Signbit(tc.want) {
				t.Fatalf("value = %v, want %v", result.Val.Float(), tc.want)
			}
		})
	}
}

func TestPromoteNumbers_PromotePow(t *testing.T) {
	// 2 ^ 1.5 = sqrt(8) ~ 2.8284...
	requirePromoteFloat(t, runBytecodeProgram(t, "return 2 ^ 1.5;", nil, promoteCtx()), math.Pow(2, 1.5))
	// int ^ float becomes legal under promote.
	requirePromoteFloat(t, runBytecodeProgram(t, "return 4 ^ 0.5;", nil, promoteCtx()), 2.0)
	// float ^ int.
	requirePromoteFloat(t, runBytecodeProgram(t, "return 2.0 ^ 3;", nil, promoteCtx()), 8.0)
	// int ^ int unchanged (stays int).
	requireInt(t, runBytecodeProgram(t, "return 2 ^ 3;", nil, promoteCtx()), 8)
}

func TestPromoteNumbers_PromoteCompare(t *testing.T) {
	requireInt(t, runBytecodeProgram(t, "return 1.0 < 2;", nil, promoteCtx()), 1)
	requireInt(t, runBytecodeProgram(t, "return 2 < 1.0;", nil, promoteCtx()), 0)
	requireInt(t, runBytecodeProgram(t, "return 1 <= 1.0;", nil, promoteCtx()), 1)
	requireInt(t, runBytecodeProgram(t, "return 1.0 > 0;", nil, promoteCtx()), 1)
	requireInt(t, runBytecodeProgram(t, "return 1 >= 1.0;", nil, promoteCtx()), 1)
}

func TestPromoteNumbers_PromoteEquality(t *testing.T) {
	requireInt(t, runBytecodeProgram(t, "return 1 == 1.0;", nil, promoteCtx()), 1)
	requireInt(t, runBytecodeProgram(t, "return 1.0 == 1;", nil, promoteCtx()), 1)
	requireInt(t, runBytecodeProgram(t, "return 1 != 1.0;", nil, promoteCtx()), 0)
	requireInt(t, runBytecodeProgram(t, "return 1 == 2.0;", nil, promoteCtx()), 0)
	requireInt(t, runBytecodeProgram(t, "return 1 != 2.0;", nil, promoteCtx()), 1)
}

// TestPromoteNumbers_PromotePowNegativeIntExponent verifies the mongoose PROMOTE
// do_power semantics for int ^ (negative int): a raw float pow with NO E_DIV
// special-case and NO IS_REAL/E_FLOAT rejection. Non-negative exponents stay int.
// Verified against Toast mongoose numbers.cc do_power (PROMOTE_NUMBERS branch).
func TestPromoteNumbers_PromotePowNegativeIntExponent(t *testing.T) {
	requirePromoteFloat(t, runBytecodeProgram(t, "return 2 ^ -1;", nil, promoteCtx()), 0.5)
	requirePromoteFloat(t, runBytecodeProgram(t, "return 10 ^ -2;", nil, promoteCtx()), 0.01)
	// (-1) ^ -1 -> -1.0 float (parens needed: unary minus binds looser than ^).
	requirePromoteFloat(t, runBytecodeProgram(t, "return (-1) ^ -1;", nil, promoteCtx()), -1.0)
	// 0 ^ -1 -> +Inf float, NOT E_DIV.
	res := runBytecodeProgram(t, "return 0 ^ -1;", nil, promoteCtx())
	if res.Flow != types.FlowReturn && res.Flow != types.FlowNormal {
		t.Fatalf("0 ^ -1 promote: flow = %v (err %s), want +Inf float", res.Flow, res.Error)
	}
	if res.Val.Type() != types.TYPE_FLOAT || !math.IsInf(res.Val.Float(), 1) {
		t.Fatalf("0 ^ -1 promote: val = %v, want +Inf float", res.Val)
	}
	// Non-negative exponent stays int.
	requireInt(t, runBytecodeProgram(t, "return 2 ^ 3;", nil, promoteCtx()), 8)
}

// TestPromoteNumbers_StrictPowUnchanged locks current strict-mode pow behavior
// (must remain byte-identical when the flag is OFF).
func TestPromoteNumbers_StrictPowUnchanged(t *testing.T) {
	requireInt(t, runBytecodeProgram(t, "return 2 ^ -1;", nil, strictCtx()), 0)
	requireInt(t, runBytecodeProgram(t, "return 10 ^ -2;", nil, strictCtx()), 0)
	requireInt(t, runBytecodeProgram(t, "return (-1) ^ -1;", nil, strictCtx()), -1)
	requireInt(t, runBytecodeProgram(t, "return 1 ^ -1;", nil, strictCtx()), 1)
	requireInt(t, runBytecodeProgram(t, "return 2 ^ 3;", nil, strictCtx()), 8)
	// 0 ^ -1 -> E_DIV (strict).
	requireError(t, runBytecodeProgram(t, "return 0 ^ -1;", nil, strictCtx()), types.E_DIV)
	// int ^ float -> E_TYPE (strict).
	requireError(t, runBytecodeProgram(t, "return 2 ^ 1.5;", nil, strictCtx()), types.E_TYPE)
}

// --- PROMOTE MODE edge cases (numbers.cc) ---

func TestPromoteNumbers_PromoteDivByZeroIsEDIV(t *testing.T) {
	// Mixed promoted divide-by-zero -> E_DIV (not E_FLOAT).
	requireError(t, runBytecodeProgram(t, "return 1 / 0.0;", nil, promoteCtx()), types.E_DIV)
	requireError(t, runBytecodeProgram(t, "return 5.0 / 0;", nil, promoteCtx()), types.E_DIV)
	// Without numeric promotion, mixed types are rejected before inspecting
	// the integer divisor's value.
	requireError(t, runBytecodeProgram(t, "return 5.0 / 0;", nil, strictCtx()), types.E_TYPE)
}

func TestPromoteNumbers_PromoteModByZeroIsEDIV(t *testing.T) {
	requireError(t, runBytecodeProgram(t, "return 5 % 0.0;", nil, promoteCtx()), types.E_DIV)
	requireError(t, runBytecodeProgram(t, "return 5.0 % 0;", nil, promoteCtx()), types.E_DIV)
}

func TestPromoteNumbers_PromoteOverflowIsEFLOAT(t *testing.T) {
	// 1.0e308 * 10 (mixed int->float) overflows to Inf -> E_FLOAT.
	requireError(t, runBytecodeProgram(t, "return 1.0e308 * 10;", nil, promoteCtx()), types.E_FLOAT)
}

func TestPromoteNumbers_PromoteMinIntDivStillInt(t *testing.T) {
	// Int / int stays on the integer branch under promote: dividing by -1
	// negates with wrap, as in strict mode.
	requireInt(t, runBytecodeProgram(t, "return -9223372036854775807 / -1;", nil, promoteCtx()), math.MaxInt64)
	requireInt(t, runBytecodeProgram(t, "x = -9223372036854775808; return x / -1;", nil, promoteCtx()), math.MinInt64)
}

// --- cluster_by_proximity reduction (proving fixture) ---

func TestPromoteNumbers_ClusterByProximityReduction(t *testing.T) {
	code := `
		threshold = 5.0;
		best_dist = threshold + 1;
		dist = 2.5;
		return dist < best_dist;
	`
	// Strict: threshold + 1 (float + int) -> E_TYPE.
	strictResult := runBytecodeProgram(t, code, nil, strictCtx())
	requireError(t, strictResult, types.E_TYPE)

	// Promote: best_dist = 6.0, dist < best_dist -> 1.
	promoteResult := runBytecodeProgram(t, code, nil, promoteCtx())
	requireInt(t, promoteResult, 1)
}

// --- membership (`in`, map values) under promote ---
// Oracle: Toast mongoose branch (PROMOTE_NUMBERS on), verified live 2026-07-01:
// {1 in {1.0}, 1.0 in {1}, 2 in {1.0, 2.0}, 1 in ["a" -> 1.0]} => {1, 1, 2, 1}
// Strict Toast master: 1 in {1.0} => 0.

func TestPromoteNumbers_StrictInMixedIsZero(t *testing.T) {
	requireInt(t, runBytecodeProgram(t, "return 1 in {1.0};", nil, strictCtx()), 0)
	requireInt(t, runBytecodeProgram(t, "return 1.0 in {1};", nil, strictCtx()), 0)
}

func TestPromoteNumbers_PromoteInList(t *testing.T) {
	requireInt(t, runBytecodeProgram(t, "return 1 in {1.0};", nil, promoteCtx()), 1)
	requireInt(t, runBytecodeProgram(t, "return 1.0 in {1};", nil, promoteCtx()), 1)
	requireInt(t, runBytecodeProgram(t, "return 2 in {1.0, 2.0};", nil, promoteCtx()), 2)
	// Non-numeric elements still match by normal equality.
	requireInt(t, runBytecodeProgram(t, `return "x" in {1.0, "x"};`, nil, promoteCtx()), 2)
	// A mixed pair that is numerically unequal does not match.
	requireInt(t, runBytecodeProgram(t, "return 2 in {1.0, 3.0};", nil, promoteCtx()), 0)
}

func TestPromoteNumbers_PromoteInMapValues(t *testing.T) {
	requireInt(t, runBytecodeProgram(t, `return 1 in ["a" -> 1.0];`, nil, promoteCtx()), 1)
	requireInt(t, runBytecodeProgram(t, `return 1 in ["a" -> 2.0];`, nil, promoteCtx()), 0)
}

// --- deep equality under promote (issue #2248) ---
// Mongoose ToastStunt utils.cc equality() compares a mixed int/float pair as
// doubles, and listequal() (list.cc) and mapequal() (map.cc) call equality()
// for every element, key and value, so the coercion holds at any depth.
// Mongoose production (2.8.0_1, PROMOTE_NUMBERS on) live eval:
// {1 == 1.0, {1} == {1.0}, ["a" -> 1] == ["a" -> 1.0]} => {1, 1, 1}.

func TestPromoteNumbers_StrictCollectionEqualityKeepsTypes(t *testing.T) {
	requireInt(t, runBytecodeProgram(t, "return {1} == {1.0};", nil, strictCtx()), 0)
	requireInt(t, runBytecodeProgram(t, `return ["a" -> 1] == ["a" -> 1.0];`, nil, strictCtx()), 0)
	requireInt(t, runBytecodeProgram(t, "return {1} in {{1.0}};", nil, strictCtx()), 0)
}

func TestPromoteNumbers_PromoteCollectionEquality(t *testing.T) {
	ctx := promoteCtx
	requireInt(t, runBytecodeProgram(t, "return {1} == {1.0};", nil, ctx()), 1)
	requireInt(t, runBytecodeProgram(t, "return {1} != {1.0};", nil, ctx()), 0)
	requireInt(t, runBytecodeProgram(t, "return {{1, \"A\"}} == {{1.0, \"a\"}};", nil, ctx()), 1)
	requireInt(t, runBytecodeProgram(t, `return ["a" -> 1] == ["a" -> 1.0];`, nil, ctx()), 1)
	requireInt(t, runBytecodeProgram(t, `return ["k" -> {1}] == ["k" -> {1.0}];`, nil, ctx()), 1)
	// mapequal walks both maps in key order and compares keys with equality().
	requireInt(t, runBytecodeProgram(t, `return [1 -> "x"] == [1.0 -> "x"];`, nil, ctx()), 1)
	requireInt(t, runBytecodeProgram(t, "return {1} == {1.5};", nil, ctx()), 0)
	requireInt(t, runBytecodeProgram(t, "return {1} == {1.0, 2};", nil, ctx()), 0)
	requireInt(t, runBytecodeProgram(t, `return ["a" -> 1] == ["a" -> 2.0];`, nil, ctx()), 0)
}

func TestPromoteNumbers_PromoteInNestedCollections(t *testing.T) {
	requireInt(t, runBytecodeProgram(t, "return {1} in {{2}, {1.0}};", nil, promoteCtx()), 2)
	requireInt(t, runBytecodeProgram(t, `return {1} in ["k" -> {1.0}];`, nil, promoteCtx()), 1)
}
