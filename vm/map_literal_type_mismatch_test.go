package vm

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func TestMapLiteralReportsInvalidKeyType(t *testing.T) {
	store := dbstore.NewStore()
	if err := store.Add(dbstore.NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, source, want string
	}{
		{"list key", "try return [1 -> 2, {} -> 3]; except e (ANY) return e[1..3]; endtry",
			`{E_TYPE, "Type mismatch (expected string, integer, object, error, float, anonymous object, waif or bool; got list)", {{130, 0, 1, 3, 9, 140, 141, 14}, 4}}`},
		{"indexed assignment", "try m = []; m[{}] = 3; except e (ANY) return e[1..3]; endtry",
			`{E_TYPE, "Type mismatch", 0}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result := runBytecodeProgram(t, tc.source, store, nil)
			if result.Flow != types.FlowReturn || result.Val.String() != tc.want {
				t.Fatalf("result = flow %v, value %s, want %s", result.Flow, result.Val, tc.want)
			}
		})
	}
}

func TestMapLiteralSelectsFirstEvaluatedError(t *testing.T) {
	for _, tc := range []struct {
		name, value, want string
	}{
		{"missing range endpoint", "m[1..3]", `{E_RANGE, "Range error", 0}`},
		{"reversed range", "m[2..1]", `{E_TYPE, "Type mismatch (expected string; got float)", {{130}, 9}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := "m = [1 -> 10, 2 -> 20]; try return [1.5.contents -> " + tc.value +
				"]; except e (ANY) return e[1..3]; endtry"
			result := runBytecodeProgram(t, source, nil, nil)
			if result.Flow != types.FlowReturn || result.Val.String() != tc.want {
				t.Fatalf("result = flow %v, value %s, want %s", result.Flow, result.Val, tc.want)
			}
		})
	}
}
