package vm

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// Toast's EOP_SCATTER reports a non-list right-hand side through
// PUSH_TYPE_MISMATCH(1, list.type, TYPE_LIST) (execute.cc), so the error value
// is {{132}, got type code}. Expected values were read from the WSL Toast
// oracle (ToastStunt 2.8.0_7).
func TestScatterTypeMismatchError(t *testing.T) {
	tests := []struct {
		name   string
		source string
		want   string
	}{
		// Nightly fuzz ToastDifferential input (issue #1517).
		{"fuzz input", `{a, ?M1=e} = { @t, ?bb ={st} = M1=ss, ?bbest} = 1`, `{E_TYPE, "Type mismatch (expected list; got integer)", {{132}, 0}}`},
		{"string", `{a} = "x"`, `{E_TYPE, "Type mismatch (expected list; got string)", {{132}, 2}}`},
		{"object with rest", `{a, @b} = #1`, `{E_TYPE, "Type mismatch (expected list; got object)", {{132}, 1}}`},
		{"float optional", `{?a} = 1.5`, `{E_TYPE, "Type mismatch (expected list; got float)", {{132}, 9}}`},
		{"map", `{a} = []`, `{E_TYPE, "Type mismatch (expected list; got map)", {{132}, 10}}`},
		{"error", `{a} = E_PERM`, `{E_TYPE, "Type mismatch (expected list; got error)", {{132}, 3}}`},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			source := "try " + test.source + "; except e (ANY) return e[1..3]; endtry"
			result := runBytecodeProgram(t, source, nil, nil)
			if result.Flow != types.FlowReturn || result.Error != types.E_NONE || result.Val.String() != test.want {
				t.Fatalf("result = flow %v, value %v, error %v; want %s", result.Flow, result.Val, result.Error, test.want)
			}
		})
	}
}
