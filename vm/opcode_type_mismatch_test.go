package vm

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestOpcodeTypeMismatchError(t *testing.T) {
	tests := []struct {
		name   string
		source string
		want   string
	}{
		{"for_range_upper", `for i in ["a"..{}] endfor`, `{E_TYPE, "Type mismatch (expected integer or object; got list)", {{0, 1}, 4}}`},
		{"for_range_lower", `for i in ["a"..1] endfor`, `{E_TYPE, "Type mismatch (expected integer or object; got string)", {{0, 1}, 2}}`},
		{"for_range_mixed", `for i in [1..#0] endfor`, `{E_TYPE, "Type mismatch (expected integer or object; got integer)", {{0, 1}, 0}}`},
		{"less", `return 1 < "a";`, `{E_TYPE, "Type mismatch (expected integer; got string)", {{0}, 2}}`},
		{"less_equal", `return "a" <= 1;`, `{E_TYPE, "Type mismatch (expected string; got integer)", {{130}, 0}}`},
		{"greater", `return {} > {};`, `{E_TYPE, "Type mismatch (expected list; got list)", {{132}, 4}}`},
		{"greater_equal", `return [] >= [];`, `{E_TYPE, "Type mismatch (expected map; got map)", {{138}, 10}}`},
		{"membership", `return 1 in "a";`, `{E_TYPE, "Type mismatch (expected list or map; got string)", {{132, 138}, 2}}`},
		{"negate", `return -"a";`, `{E_TYPE, "Type mismatch (expected integer or float; got string)", {{0, 9}, 2}}`},
		{"push_ref_base", `x = 1; x[1][1] = 2;`, `{E_TYPE, "Type mismatch (expected list, map or waif; got integer)", {{132, 138, 141}, 0}}`},
		{"push_ref_list_index", `x = {{1}}; x["a"][1] = 2;`, `{E_TYPE, "Type mismatch (expected integer; got string)", {{0}, 2}}`},
		{"push_ref_map_key", `x = [1 -> {1}]; x[{}][1] = 2;`, `{E_TYPE, "Type mismatch (expected string, integer, object, error, float, anonymous object, waif or bool; got list)", {{130, 0, 1, 3, 9, 140, 141, 14}, 4}}`},
		{"range_base", `return 1["a"..{}];`, `{E_TYPE, "Type mismatch (expected list, map or string; got integer)", {{132, 138, 130}, 0}}`},
		{"range_list_upper", `return {1}["a"..{}];`, `{E_TYPE, "Type mismatch (expected integer; got list)", {{0}, 4}}`},
		{"range_string_lower", `return "a"[{}..1];`, `{E_TYPE, "Type mismatch (expected integer; got list)", {{0}, 4}}`},
		{"range_map_upper", `return [1 -> 2][{}..[]];`, `{E_TYPE, "Type mismatch (expected string, integer, object, error, float, anonymous object, waif or bool; got map)", {{130, 0, 1, 3, 9, 140, 141, 14}, 10}}`},
		{"range_map_lower", `return [1 -> 2][{}..1];`, `{E_TYPE, "Type mismatch (expected string, integer, object, error, float, anonymous object, waif or bool; got list)", {{130, 0, 1, 3, 9, 140, 141, 14}, 4}}`},
		{"get_prop_base", `x = 1; return x.foo;`, `{E_TYPE, "Type mismatch (expected string; got integer)", {{130}, 0}}`},
		{"get_prop_string_base", `return "a".foo;`, `{E_TYPE, "Type mismatch (expected object; got string)", {{1}, 2}}`},
		{"get_prop_name", `return "a".(1);`, `{E_TYPE, "Type mismatch (expected string; got integer)", {{130}, 0}}`},
		{"set_prop_base", `x = 1; x.foo = 2;`, `{E_TYPE, "Type mismatch (expected string; got integer)", {{130}, 0}}`},
		{"set_prop_name", `#0.(1) = 2;`, `{E_TYPE, "Type mismatch (expected string; got integer)", {{130}, 0}}`},
		{"fork_delay", `fork ("a") endfork`, `{E_TYPE, "Type mismatch (expected integer or float; got string)", {{0, 9}, 2}}`},
		{"first_marker", `return 1[^];`, `{E_TYPE, "Type mismatch (expected string, list or map; got integer)", {{130, 132, 138}, 0}}`},
		{"last_marker", `return 1[$];`, `{E_TYPE, "Type mismatch (expected string, list or map; got integer)", {{130, 132, 138}, 0}}`},
		{"iteration", `for i in (1) endfor`, `{E_TYPE, "Type mismatch (expected string, list or map; got integer)", {{130, 132, 138}, 0}}`},
		{"indexed_iteration", `for i, j in (1) endfor`, `{E_TYPE, "Type mismatch (expected string, list or map; got integer)", {{130, 132, 138}, 0}}`},
		{"mixed_numeric_ordering", `return 1 < 2.0;`, `{E_TYPE, "Type mismatch", 0}`},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			source := "try " + test.source + " except e (E_TYPE) return e[1..3]; endtry return 0;"
			result := runBytecodeProgram(t, source, nil, nil)
			if result.Flow != types.FlowReturn || result.Error != types.E_NONE || result.Val.String() != test.want {
				t.Fatalf("result = flow %v, value %v, error %v; want %s", result.Flow, result.Val, result.Error, test.want)
			}
		})
	}
}

func TestMapRangeMismatchReportsAnonymousUpperBound(t *testing.T) {
	machine := NewVM(nil, nil)
	machine.Push(types.NewEmptyMap())
	machine.Push(types.NewList(nil))
	machine.Push(types.NewAnon(123))
	err := machine.executeRange()
	mismatch, ok := err.(MooError)
	if !ok || mismatch.Code != types.E_TYPE {
		t.Fatalf("range error = %v, want E_TYPE", err)
	}
	wantMessage := "Type mismatch (expected string, integer, object, error, float, anonymous object, waif or bool; got anonymous object)"
	wantValue := "{{130, 0, 1, 3, 9, 140, 141, 14}, 12}"
	if mismatch.detail() != wantMessage || mismatch.errValue().String() != wantValue {
		t.Fatalf("range error = %q, %v; want %q, %s", mismatch.detail(), mismatch.errValue(), wantMessage, wantValue)
	}
}
