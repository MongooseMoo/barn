package vm

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// Toast's shared OP_MULT/OP_MINUS/OP_DIV/OP_MOD handler reports E_TYPE through
// PUSH_TYPE_MISMATCH(2, lhs non-numeric ? lhs : rhs, TYPE_INT, TYPE_FLOAT)
// (execute.cc). Expected values were read from the WSL Toast oracle
// (ToastStunt 2.8.0_7, /root/src/toaststunt/build-release/moo).
func TestArithTypeMismatchError(t *testing.T) {
	tests := []struct {
		name   string
		source string
		want   string
	}{
		// Nightly fuzz ToastDifferential input (issue #1322): the % chain
		// reduces to float % integer.
		{"fuzz input", `184-----------4----------------64709E5%-255%616`, `{E_TYPE, "Type mismatch (expected integer or float; got integer)", {{0, 9}, 0}}`},
		{"float % integer", `1.0 % 2`, `{E_TYPE, "Type mismatch (expected integer or float; got integer)", {{0, 9}, 0}}`},
		{"integer % float", `1 % 2.0`, `{E_TYPE, "Type mismatch (expected integer or float; got float)", {{0, 9}, 9}}`},
		{"string % integer", `"a" % 1`, `{E_TYPE, "Type mismatch (expected integer or float; got string)", {{0, 9}, 2}}`},
		{"integer % string", `1 % "a"`, `{E_TYPE, "Type mismatch (expected integer or float; got string)", {{0, 9}, 2}}`},
		{"object % object", `#1 % #1`, `{E_TYPE, "Type mismatch (expected integer or float; got object)", {{0, 9}, 1}}`},
		{"list % float", `{} % 1.0`, `{E_TYPE, "Type mismatch (expected integer or float; got list)", {{0, 9}, 4}}`},
		{"integer - float", `1 - 1.0`, `{E_TYPE, "Type mismatch (expected integer or float; got float)", {{0, 9}, 9}}`},
		{"float - integer", `1.0 - 1`, `{E_TYPE, "Type mismatch (expected integer or float; got integer)", {{0, 9}, 0}}`},
		{"string - string", `"a" - "b"`, `{E_TYPE, "Type mismatch (expected integer or float; got string)", {{0, 9}, 2}}`},
		{"map - integer", `[] - 1`, `{E_TYPE, "Type mismatch (expected integer or float; got map)", {{0, 9}, 10}}`},
		{"integer - list", `1 - {}`, `{E_TYPE, "Type mismatch (expected integer or float; got list)", {{0, 9}, 4}}`},
		{"integer * float", `1 * 1.0`, `{E_TYPE, "Type mismatch (expected integer or float; got float)", {{0, 9}, 9}}`},
		{"list * integer", `{1} * 2`, `{E_TYPE, "Type mismatch (expected integer or float; got list)", {{0, 9}, 4}}`},
		{"integer * string", `2 * "x"`, `{E_TYPE, "Type mismatch (expected integer or float; got string)", {{0, 9}, 2}}`},
		{"error * float", `E_PERM * 1.5`, `{E_TYPE, "Type mismatch (expected integer or float; got error)", {{0, 9}, 3}}`},
		{"integer / float", `1 / 1.0`, `{E_TYPE, "Type mismatch (expected integer or float; got float)", {{0, 9}, 9}}`},
		{"float / object", `1.0 / #3`, `{E_TYPE, "Type mismatch (expected integer or float; got object)", {{0, 9}, 1}}`},
		{"string / list", `"a" / {}`, `{E_TYPE, "Type mismatch (expected integer or float; got string)", {{0, 9}, 2}}`},
		{"integer / zero float", `1 / 0.0`, `{E_TYPE, "Type mismatch (expected integer or float; got float)", {{0, 9}, 9}}`},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			source := "try return " + test.source + "; except e (ANY) return e[1..3]; endtry"
			result := runBytecodeProgram(t, source, nil, nil)
			if result.Flow != types.FlowReturn || result.Error != types.E_NONE || result.Val.String() != test.want {
				t.Fatalf("result = flow %v, value %v, error %v; want %s", result.Flow, result.Val, result.Error, test.want)
			}
		})
	}
}
