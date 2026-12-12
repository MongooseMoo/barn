package builtins

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestANSITagPasses(t *testing.T) {
	testCases := []struct {
		builtin string
		input   string
		want    string
	}{
		{"parse_ansi", "[gray][grey][GRAY]", "\x1b[1;30m\x1b[1;30m\x1b[1;30m"},
		{"parse_ansi", "[nu[null]ll]", ""},
		{"parse_ansi", "[nu[nu[null]ll]ll]", "[null]"},
		{"parse_ansi", "[re[null]d]", "[red]"},
		{"parse_ansi", "[re[red]d]", "[re\x1b[31md]"},
		{"parse_ansi", "[blinK][b:red][unknown]", "[blinK]\x1b[41m[unknown]"},
		{"parse_ansi", "plain ][unused][MAGENTA][b:MAGENTA][nu[NULL]ll][", "plain ][unused]\x1b[35m\x1b[45m["},
		{"remove_ansi", "[b:[red]blue]", ""},
		{"remove_ansi", "[b:[magenta]purple]", ""},
		{"remove_ansi", "[re[red]d]", "[red]"},
		{"remove_ansi", "[re[blue]d]", "[red]"},
		{"remove_ansi", "[nu[null]ll]", "[null]"},
		{"remove_ansi", "[blinK][b:red][unknown]", "[blinK][unknown]"},
		{"remove_ansi", "plain ][unused][MAGENTA][b:MAGENTA][NULL][", "plain ][unused]["},
		{"remove_ansi", "[RANDOM]color[normal]", "color"},
	}
	ctx := newTestExecution()
	for _, tc := range testCases {
		t.Run(tc.builtin+" "+tc.input, func(t *testing.T) {
			got := admitTestBuiltin(tc.builtin, ctx, []types.Value{types.NewStr(tc.input)})
			if got.Flow != types.FlowNormal || got.Val.Str() != tc.want {
				t.Errorf("%s(%q) = %q (flow %v), want %q", tc.builtin, tc.input, got.Val.Str(), got.Flow, tc.want)
			}
		})
	}
}

func TestANSITagAdmission(t *testing.T) {
	testCases := []struct {
		name string
		args []types.Value
		want types.ErrorCode
	}{
		{"wrong type", []types.Value{types.NewInt(1)}, types.E_TYPE},
		{"too few arguments", nil, types.E_ARGS},
		{"too many arguments", []types.Value{types.NewStr(""), types.NewInt(1)}, types.E_ARGS},
	}
	ctx := newTestExecution()
	for _, builtin := range []string{"parse_ansi", "remove_ansi"} {
		for _, tc := range testCases {
			t.Run(builtin+" "+tc.name, func(t *testing.T) {
				got := admitTestBuiltin(builtin, ctx, tc.args)
				if got.Flow != types.FlowException || got.Error != tc.want {
					t.Errorf("%s with %s returned error %v (flow %v), want %v", builtin, tc.name, got.Error, got.Flow, tc.want)
				}
			})
		}
	}
}
