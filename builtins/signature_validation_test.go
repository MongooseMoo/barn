package builtins

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestSignatureValidationPaths(t *testing.T) {
	typ := int64(types.TYPE_STR)
	sig := Signature{MinArgs: 1, MaxArgs: -1, ArgTypes: []int64{typ}, VariadicType: &typ}
	i, s := types.NewInt(1), types.NewStr("x")
	check := func(want types.ErrorCode, pos int, args ...types.Value) {
		t.Helper()
		code, idx, expected := validateFunctionArgs(&sig, args)
		if code != want || pos != idx || (code == types.E_TYPE && expected != typ) {
			t.Fatalf("got (%v,%d,%d) for %v", code, idx, expected, args)
		}
	}
	check(types.E_ARGS, 0)
	check(types.E_TYPE, 0, i)
	check(types.E_NONE, 0, s)
	sig.Alternatives = map[int][]int64{0: {argNumeric}}
	check(types.E_NONE, 0, s, s)
	check(types.E_NONE, 0, i, s)
	check(types.E_TYPE, 1, i, i)
}

func BenchmarkSignatureValidation(b *testing.B) {
	sig := Signature{MinArgs: 3, MaxArgs: 3, ArgTypes: []int64{argNumeric, argNumeric, argFlag}}
	args := []types.Value{types.NewInt(1), types.NewInt(2), types.NewInt(0)}
	for b.Loop() {
		if code, _, _ := validateFunctionArgs(&sig, args); code != types.E_NONE {
			b.Fatal(code)
		}
	}
}
