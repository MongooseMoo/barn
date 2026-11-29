package vm

import (
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// A try with 256 except arms compiles, as in Toast, whose clause count byte
// holds 256 as 0. Every arm is installed: an error only the last arm names is
// caught there, and a body that raises nothing leaves the try normally.
func TestTryWithTwoHundredFiftySixArms(t *testing.T) {
	arms := strings.Repeat("except (E_DIV) r = -1; ", 255) + "except (E_TYPE) r = 256; "
	for _, tc := range []struct{ body, want string }{
		{`r = 1 + "a";`, "{256, 5}"},
		{`r = 1;`, "{1, 5}"},
	} {
		result := runBytecodeProgram(t, "r = 0; try "+tc.body+" "+arms+"endtry return {r, 5};", nil, nil)
		if result.Flow != types.FlowReturn || result.Val.String() != tc.want {
			t.Fatalf("body %q: result %+v, want %s", tc.body, result, tc.want)
		}
	}
}
