package vm

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// Toast's list-building splice opcodes (OP_CHECK_LIST_FOR_SPLICE,
// OP_LIST_APPEND, OP_LIST_ADD_TAIL in execute.cc) report a non-list operand
// through PUSH_TYPE_MISMATCH(1, type, TYPE_LIST), so the error value is
// {{132}, got type code}. Expected values were read from the WSL Toast oracle
// (ToastStunt 2.8.0_7).
func TestSpliceTypeMismatchError(t *testing.T) {
	tests := []struct {
		name   string
		source string
		want   string
	}{
		// Nightly fuzz ToastDifferential input (issue #1611).
		{"fuzz input", `l = {1, {2,@3, 4}, 5}; l[2][2..3] = {9}; return l;`, `{E_TYPE, "Type mismatch (expected list; got integer)", {{132}, 0}}`},
		{"middle integer", `return {2, @3, 4};`, `{E_TYPE, "Type mismatch (expected list; got integer)", {{132}, 0}}`},
		{"only string", `return {@"x"};`, `{E_TYPE, "Type mismatch (expected list; got string)", {{132}, 2}}`},
		{"trailing map", `return {1, @[]};`, `{E_TYPE, "Type mismatch (expected list; got map)", {{132}, 10}}`},
		{"leading object", `return {@#1, 2};`, `{E_TYPE, "Type mismatch (expected list; got object)", {{132}, 1}}`},
		{"builtin args", `return length(@5);`, `{E_TYPE, "Type mismatch (expected list; got integer)", {{132}, 0}}`},
		{"verb args", `return #0:foo(@1.5);`, `{E_TYPE, "Type mismatch (expected list; got float)", {{132}, 9}}`},
		{"error before list", `return {1, @E_PERM, @{}};`, `{E_TYPE, "Type mismatch (expected list; got error)", {{132}, 3}}`},
		{"variable", `x = 3; return {@x};`, `{E_TYPE, "Type mismatch (expected list; got integer)", {{132}, 0}}`},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			source := "try " + test.source + " except e (ANY) return e[1..3]; endtry"
			result := runBytecodeProgram(t, source, nil, nil)
			if result.Flow != types.FlowReturn || result.Error != types.E_NONE || result.Val.String() != test.want {
				t.Fatalf("result = flow %v, value %v, error %v; want %s", result.Flow, result.Val, result.Error, test.want)
			}
		})
	}
}
