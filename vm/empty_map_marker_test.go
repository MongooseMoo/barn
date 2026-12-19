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

// Toast pushes none for ^ and $ on an empty map in a range too (execute.cc
// EOP_FIRST/EOP_LAST), and OP_RANGE_REF orders the bounds with compare()
// (utils.cc), which orders values of different types by type code: none (6)
// sorts after an integer, object or error and before a float or string, so a
// from-bound that sorts after the to-bound gives [] before any key lookup.
// Expected values were read from the WSL Toast oracle (ToastStunt 2.8.0_7)
// through scripts/fuzz_differential.py. Issue #1207.
func TestEmptyMapRangeBoundIsNone(t *testing.T) {
	tests := []struct {
		name   string
		source string
		want   string
	}{
		{"first before error", `return [][^..E_RECMOVE];`, `[]`},
		{"last before integer", `m = []; return m[$..3];`, `[]`},
		{"first before object", `return [][^..#-1];`, `[]`},
		{"last before error", `return [][$..E_PERM];`, `[]`},
		{"float before first", `return [][1.0..^];`, `[]`},
		{"first before float", `try return [][^..1.0]; except e (ANY) return e[1..3]; endtry`, `{E_RANGE, "Range error", 0}`},
		{"first before string", `try return [][^.."a"]; except e (ANY) return e[1..3]; endtry`, `{E_RANGE, "Range error", 0}`},
		{"range assignment", `m = []; try m[^..E_PERM] = ["a" -> 1]; except e (ANY) return e[1..3]; endtry return m;`, `{E_RANGE, "Range error", 0}`},
		{"range assignment list bound", `m = []; try m[^..{}] = ["a" -> 1]; except e (ANY) return e[1..3]; endtry return m;`, `{E_TYPE, "Type mismatch (expected string, integer, object, error, float, anonymous object, waif or bool; got list)", {{130, 0, 1, 3, 9, 140, 141, 14}, 4}}`},
		// Index assignment and a nested reference through the none: Toast's
		// OP_PUSH_REF looks it up and finds nothing, and OP_INDEXSET and
		// OP_MAP_INSERT raise E_RANGE for it (execute.cc at Toast
		// origin/master; the pinned oracle panics on the index assignment).
		{"nested reference", `m = []; try m[^][1] = 2; except e (ANY) return e[1..3]; endtry return m;`, `{E_RANGE, "Range error", 0}`},
		{"nested range assignment", `m = ["a" -> []]; try m["a"][^..E_PERM] = ["b" -> 1]; except e (ANY) return e[1..3]; endtry return m;`, `{E_RANGE, "Range error", 0}`},
		{"index assignment", `m = []; try m[^] = 1; except e (ANY) return e[1..3]; endtry return m;`, `{E_RANGE, "Range error", 0}`},
		// Both bounds none: compare() of two nones is 0 at Toast origin/master
		// (utils.cc), so the missing key is E_RANGE; the pinned oracle panics.
		{"first and last", `try return [][^..$]; except e (ANY) return e[1..3]; endtry`, `{E_RANGE, "Range error", 0}`},
		// Nightly fuzz ToastDifferential inputs (issue #1207).
		{"issue 1207 empty map from a reversed range", "try " + "n = 2147483648; f = 0.0; s = \"a%\"; l = {18446744073709551615, 96, \" a%\\\\\\\"1\"}; m = [\"\\\\\" -> 9223372036854775808, 255 -> \"\"]; o = #-1; return (o = [f.contents in 9223372036854775807[$] -> m[s..o][^..E_RECMOVE], s -> n.location, m -> 18446744073709551615]):v(@([listdelete({152 in m, n, m < m, s[$] = m}, s) -> ``o ! E_INVIND, n' ! ANY', n -> n])[n], @n);" + " except e (ANY) return e[1..3]; endtry", `{E_TYPE, "Type mismatch (expected string; got float)", {{130}, 9}}`},
		// Its other input, reduced: task_local() is [] there, and ~ of the empty
		// range is the error.
		{"issue 1207 task_local reduced", `x = []; try return {~x[$..3], 1}; except e (ANY) return e[1..3]; endtry`, `{E_TYPE, "Type mismatch (expected integer; got map)", {{0}, 10}}`},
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
