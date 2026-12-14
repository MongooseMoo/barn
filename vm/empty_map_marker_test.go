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

// Toast's mapdelete() and maphaskey() raise E_TYPE only for a list or map key
// (map.cc is_collection()); a TYPE_NONE key from ^ or $ on an empty map is
// simply not found. Expected values were read from the WSL Toast oracle
// (ToastStunt 2.8.0_7).
func TestEmptyMapMarkerAsMapBuiltinKey(t *testing.T) {
	tests := []struct {
		name   string
		source string
		want   string
	}{
		// Nightly fuzz ToastDifferential input (issue #2212), reduced.
		{"issue 2212 fuzz input", `try return ([])[(1 ? 2.25 | $) - mapdelete([], $)]; except e (ANY) return e[1..3]; endtry`, `{E_RANGE, "Range error", 0}`},
		{"mapdelete", `try return ([])[mapdelete(["a" -> 1], $)]; except e (ANY) return e[1..3]; endtry`, `{E_RANGE, "Range error", 0}`},
		{"mapdelete key list", `try return ([])[mapdelete(["a" -> 1], {$})]; except e (ANY) return e[1..3]; endtry`, `{E_RANGE, "Key >>Unknown value<< not found in map", >>Unknown value<<}`},
		{"mapdelete key list after a present key", `try return ([])[mapdelete([1 -> 1], {1, $})]; except e (ANY) return e[1..3]; endtry`, `{E_RANGE, "Key >>Unknown value<< not found in map", >>Unknown value<<}`},
		{"mapdelete key list before a list key", `try return ([])[mapdelete([1 -> 1], {$, {}})]; except e (ANY) return e[1..3]; endtry`, `{E_RANGE, "Key >>Unknown value<< not found in map", >>Unknown value<<}`},
		{"maphaskey", `try return ([])[maphaskey(["a" -> 1], $) + 5]; except e (ANY) return e[1..3]; endtry`, `{E_RANGE, "Range error", 0}`},
		{"maphaskey case sensitive", `try return ([])[maphaskey([], $, 1)]; except e (ANY) return e[1..3]; endtry`, `{E_RANGE, "Range error", 0}`},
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

// Toast's become_integer and become_float (numbers.cc) have no TYPE_NONE case:
// they log "Impossible var type: 6" and succeed, so toint(), toobj() and
// tofloat() of ^ or $ on an empty map return an integer, an object and a float. Toast leaves the value
// uninitialized, so only the type is pinned. Expected results were read from
// the WSL Toast oracle (ToastStunt 2.8.0_7).
func TestEmptyMapMarkerNumericConversion(t *testing.T) {
	tests := []struct {
		name   string
		source string
		want   string
	}{
		// Nightly fuzz ToastDifferential input (issue #2249), reduced to its
		// failing statement.
		{"issue 2249 fuzz input", "n = 0; try if (`[] ! E_INVARG => 18446744073709551615'[tofloat(``^ ! ANY => n' ! ANY')[n..n]]) endif except e (ANY) return e[1..3]; endtry", `{E_TYPE, "Type mismatch (expected list, map or string; got float)", {{132, 138, 130}, 9}}`},
		{"tofloat", `x = {}; try return [][(x = {typeof(tofloat(^)), typeof(tofloat($))}) && 99]; except (ANY) return x; endtry`, `{9, 9}`},
		{"toint", `x = {}; try return [][(x = {typeof(toint(^)), typeof(toint($))}) && 99]; except (ANY) return x; endtry`, `{0, 0}`},
		{"toobj", `x = {}; try return [][(x = {typeof(toobj(^))}) && 99]; except (ANY) return x; endtry`, `{1}`},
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
