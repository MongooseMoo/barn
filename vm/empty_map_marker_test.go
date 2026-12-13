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
		// Nightly fuzz ToastDifferential input (issue #2203) reduced to
		// arithmetic on ^ inside an empty map's index: the operand is
		// "unknown type" (6), not an integer.
		{"issue 2203 fuzz input", `try return ([])[2.25 - ^]; except e (ANY) return e[1..3]; endtry`, `{E_TYPE, "Type mismatch (expected integer or float; got unknown type)", {{0, 9}, 6}}`},
		{"int minus", `try return [][2 - ^]; except e (ANY) return e[1..3]; endtry`, `{E_TYPE, "Type mismatch (expected integer or float; got unknown type)", {{0, 9}, 6}}`},
		{"last times float", `try return [][$ * 2.0]; except e (ANY) return e[1..3]; endtry`, `{E_TYPE, "Type mismatch (expected integer or float; got unknown type)", {{0, 9}, 6}}`},
		{"divide", `try return [][2 / ^]; except e (ANY) return e[1..3]; endtry`, `{E_TYPE, "Type mismatch (expected integer or float; got unknown type)", {{0, 9}, 6}}`},
		{"modulo", `try return [][2 % ^]; except e (ANY) return e[1..3]; endtry`, `{E_TYPE, "Type mismatch (expected integer or float; got unknown type)", {{0, 9}, 6}}`},
		{"negate", `try return [][-^]; except e (ANY) return e[1..3]; endtry`, `{E_TYPE, "Type mismatch (expected integer or float; got unknown type)", {{0, 9}, 6}}`},
		{"int plus", `try return [][2 + ^]; except e (ANY) return e[1..3]; endtry`, `{E_TYPE, "Type mismatch (expected integer; got unknown type)", {{0}, 6}}`},
		{"float plus", `try return [][2.0 + ^]; except e (ANY) return e[1..3]; endtry`, `{E_TYPE, "Type mismatch (expected float; got unknown type)", {{9}, 6}}`},
		{"string plus", `try return []["a" + ^]; except e (ANY) return e[1..3]; endtry`, `{E_TYPE, "Type mismatch (expected string; got unknown type)", {{130}, 6}}`},
		{"power", `try return [][2 ^ ^]; except e (ANY) return e[1..3]; endtry`, `{E_TYPE, "Type mismatch", 0}`},
		{"less than", `try return [][^ < 0]; except e (ANY) return e[1..3]; endtry`, `{E_TYPE, "Type mismatch (expected unknown type; got integer)", {{6}, 0}}`},
		{"bitwise and", `try return [][^ &. 1]; except e (ANY) return e[1..3]; endtry`, `{E_TYPE, "Type mismatch (expected integer; got unknown type)", {{0}, 6}}`},
		{"complement", `try return [][~^]; except e (ANY) return e[1..3]; endtry`, `{E_TYPE, "Type mismatch (expected integer; got unknown type)", {{0}, 6}}`},
		{"shift", `try return [][^ << 1]; except e (ANY) return e[1..3]; endtry`, `{E_TYPE, "Type mismatch (expected integer; got unknown type)", {{0}, 6}}`},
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
