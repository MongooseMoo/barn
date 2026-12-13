package vm

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// Nightly fuzz ToastDifferential input (issue #2136). Toast's distance()
// returns inf.0 for {3e+300, 1.0} to {255, 255}, so adding 2.25 raises
// E_FLOAT before the property read and verb call are reached. Expected values
// were read from the WSL Toast oracle (ToastStunt 2.8.0_7).
func TestDistanceOverflowFuzzInput(t *testing.T) {
	tests := []struct {
		name   string
		source string
		want   string
	}{
		{"fuzz input", "n = 9223372036854775808;\n" +
			"f = 710.4;\n" +
			"s = \"a%e\\\"%\\\"\";\n" +
			"l = {1, 255, \"\\\"e\\\\\\\\\"};\n" +
			"m = [\"%\\\\\" -> 1, 9223372036854775807 -> \"1%\\\"\"];\n" +
			"o = #-1;\n" +
			"for m in [is_member(caller_perms(), `l ! ANY', 1) ? f | (2.25 + distance({3e+300, 1.0}, {255, 255})).owner:({\"%\\\"%\\\"\":foo(2147483648, 3, f) ^ 10[9223372036854775808], 1[o][E_INVIND[$..#-1]], n, @710.4[#2..^]})()..n]\n" +
			"endfor\n" +
			"n;", `{E_FLOAT, "Floating-point arithmetic error", 0}`},
		{"distance value", "return distance({3e+300, 1.0}, {255, 255});", `inf.0`},
		{"sum with distance", "return 2.25 + distance({3e+300, 1.0}, {255, 255});", `{E_FLOAT, "Floating-point arithmetic error", 0}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			source := "try " + test.source + "\nexcept e (ANY) return e[1..3]; endtry"
			result := runBytecodeProgram(t, source, nil, nil)
			if result.Flow != types.FlowReturn || result.Error != types.E_NONE || result.Val.String() != test.want {
				t.Fatalf("result = flow %v, value %v, error %v; want %s", result.Flow, result.Val, result.Error, test.want)
			}
		})
	}
}
