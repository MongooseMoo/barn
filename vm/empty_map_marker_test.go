package vm

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// Toast's EOP_FIRST and EOP_LAST push var_ref(none) for ^ and $ on an empty
// map (execute.cc): a TYPE_NONE value (code 6, "unknown type"), the type of an
// unassigned variable. Expected values were read from the WSL Toast oracle
// (ToastStunt 2.8.0_7).
func TestEmptyMapIndexMarkerIsNone(t *testing.T) {
	tests := []struct {
		name   string
		source string
		want   string
	}{
		// Nightly fuzz ToastDifferential input (issue #2145) reduced to the
		// scatter of ^ inside an empty map's index.
		{"fuzz input", `try return [][{@x, l, y} = ^]; except e (ANY) return e[1..3]; endtry`, `{E_TYPE, "Type mismatch (expected list; got unknown type)", {{132}, 6}}`},
		{"last", `try return [][{a} = $]; except e (ANY) return e[1..3]; endtry`, `{E_TYPE, "Type mismatch (expected list; got unknown type)", {{132}, 6}}`},
		{"index", `try return [][^]; except e (ANY) return e[1..3]; endtry`, `{E_RANGE, "Range error", 0}`},
		{"assigned variable is unbound", `x = []; try x[y = ^]; except (ANY) endtry try return y; except e (ANY) return e[1..3]; endtry`, `{E_VARNF, "Variable not found: y", {#-1, "y"}}`},
		{"nonempty map keeps keys", `return {["a" -> 1, "b" -> 2][^], ["a" -> 1, "b" -> 2][$]};`, `{1, 2}`},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result := runBytecodeProgram(t, test.source, nil, nil)
			if result.Flow != types.FlowReturn || result.Error != types.E_NONE || result.Val.String() != test.want {
				t.Fatalf("result = flow %v, value %v, error %v; want %s", result.Flow, result.Val, result.Error, test.want)
			}
		})
	}
}
