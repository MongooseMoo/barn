package vm

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// Toast raises E_VARNF through PUSH_X_NOT_FOUND (execute.cc), whose value is
// {#-1, name}: a handler sees it as the error list's third element.
func TestVariableNotFoundErrorValue(t *testing.T) {
	tests := []struct {
		name   string
		source string
		want   string
	}{
		// Nightly fuzz ToastDifferential input (issue #1113).
		{"fuzz input", "try retur/ 0; except e (ANY) return e[1..3]; endtry", `{E_VARNF, "Variable not found: retur", {#-1, "retur"}}`},
		{"read", "try x; except e (ANY) return e[3]; endtry", `{#-1, "x"}`},
		{"assignment base", "try y[1] = 2; except e (ANY) return e[3]; endtry", `{#-1, "y"}`},
		{"other errors keep 0", "try 1 / 0; except e (ANY) return e[3]; endtry", "0"},
		// Nightly fuzz ToastDifferential input (issue #1934). Toast names a
		// variable as its parser first interns it (parser.y find_id): an
		// assignment's target before its value, and a loop, fork or except
		// variable or an optional scatter target after what follows it.
		{"fuzz input 1934", "try l = {{.1, L}, {3, 4}}; l[$][^..$] = {}; l[^][$vv..^] =l[$][^..$] = {}; except e (ANY) return e[1..3]; endtry", `{E_VARNF, "Variable not found: l", {#-1, "l"}}`},
		// Nightly fuzz ToastDifferential input (issue #2177): the range-sum
		// fast path read the unbound accumulator as 0 (fixed by PR #2147).
		{"fuzz input 2177", "try n = 1;; for x in [1..n] t = t + x; endfor rett / 1; except e (ANY) return e[1..3]; endtry", `{E_VARNF, "Variable not found: t", {#-1, "t"}}`},
		{"assignment target first", "try x = (L = l); except e (ANY) return e[2]; endtry", `"Variable not found: L"`},
		{"scatter target first", "try {a, B} = {b}; except e (ANY) return e[2]; endtry", `"Variable not found: B"`},
		{"scatter rest first", "try {a, @B} = {b}; except e (ANY) return e[2]; endtry", `"Variable not found: B"`},
		{"optional target after default", "try {a, ?B = b} = {1}; except e (ANY) return e[2]; endtry", `"Variable not found: b"`},
		{"for after collection", "try for X in ({x}) endfor except e (ANY) return e[2]; endtry", `"Variable not found: x"`},
		{"range for after bounds", "try for X in [1..x] endfor except e (ANY) return e[2]; endtry", `"Variable not found: x"`},
		{"for after body", "try for V, K in ({}) k; endfor return k; except e (ANY) return e[2]; endtry", `"Variable not found: k"`},
		{"except variable after body", "try try 1; except E (ANY) e; endtry return e; except err (ANY) return err[2]; endtry", `"Variable not found: e"`},
		{"first read", "try x = L; l = 1; except e (ANY) return e[2]; endtry", `"Variable not found: L"`},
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
