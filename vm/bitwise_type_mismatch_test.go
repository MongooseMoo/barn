package vm

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// Toast's EOP_BITOR/EOP_BITAND/EOP_BITXOR and EOP_BITSHL/EOP_BITSHR handlers
// report E_TYPE through PUSH_TYPE_MISMATCH(1, lhs_type != TYPE_INT ? lhs_type :
// rhs_type, TYPE_INT), and EOP_COMPLEMENT through PUSH_TYPE_MISMATCH(1,
// arg_type, TYPE_INT) (execute.cc). Expected values were read from the WSL
// Toast oracle (ToastStunt 2.8.0_7, /root/src/toaststunt/build-release/moo).
func TestBitwiseTypeMismatchError(t *testing.T) {
	tests := []struct {
		name   string
		source string
		want   string
	}{
		// Nightly fuzz ToastDifferential input (issue #1511): parses as
		// (0 |. 0.0) < 0.
		{"fuzz input", `0|.0.<0`, `{E_TYPE, "Type mismatch (expected integer; got float)", {{0}, 9}}`},
		{"integer &. list", `1 &. {}`, `{E_TYPE, "Type mismatch (expected integer; got list)", {{0}, 4}}`},
		{"float &. integer", `1.5 &. 2`, `{E_TYPE, "Type mismatch (expected integer; got float)", {{0}, 9}}`},
		{"string |. float", `"a" |. 1.0`, `{E_TYPE, "Type mismatch (expected integer; got string)", {{0}, 2}}`},
		{"string ^. integer", `"a" ^. 1`, `{E_TYPE, "Type mismatch (expected integer; got string)", {{0}, 2}}`},
		{"integer << float", `1 << 2.0`, `{E_TYPE, "Type mismatch (expected integer; got float)", {{0}, 9}}`},
		{"map << integer", `[] << 1`, `{E_TYPE, "Type mismatch (expected integer; got map)", {{0}, 10}}`},
		{"list >> integer", `{} >> 1`, `{E_TYPE, "Type mismatch (expected integer; got list)", {{0}, 4}}`},
		{"integer >> object", `1 >> #1`, `{E_TYPE, "Type mismatch (expected integer; got object)", {{0}, 1}}`},
		{"~float", `~1.0`, `{E_TYPE, "Type mismatch (expected integer; got float)", {{0}, 9}}`},
		{"~error", `~E_PERM`, `{E_TYPE, "Type mismatch (expected integer; got error)", {{0}, 3}}`},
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
