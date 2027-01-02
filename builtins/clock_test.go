package builtins

import (
	"runtime"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// Toast prints the year with strftime's %Y, which glibc does not pad, and
// refuses only a year that does not fit tm_year.
func TestCtimeYear(t *testing.T) {
	ctx := newTestExecution()
	for _, test := range []struct {
		seconds int64
		year    string // empty: E_INVARG
	}{
		{-62120000000, "1"},
		{-62150000000, "0"},
		{-62200000000, "-2"},
		{-59000000000, "100"},
		{1_000_000_000, "2001"},
		{253418000000, "10000"},
		{-67767976230000000, "-2147479708"},
		{-67768040600000000, "-2147481748"},
		{-67768040609800000, ""},
	} {
		result := admitTestBuiltin("ctime", ctx, []types.Value{types.NewInt(test.seconds)})
		if test.year == "" {
			if result.Error != types.E_INVARG {
				t.Errorf("ctime(%d) = %+v, want E_INVARG", test.seconds, result)
			}
			continue
		}
		if !result.IsNormal() {
			t.Errorf("ctime(%d) = %+v, want year %s", test.seconds, result, test.year)
			continue
		}
		if words := strings.Fields(result.Val.Str()); len(words) < 5 || words[4] != test.year {
			t.Errorf("ctime(%d) = %q, want year %s", test.seconds, result.Val.Str(), test.year)
		}
	}
}

// ftime(1) and ftime(2) read the system's monotonic clocks, which started with
// the machine and not with this process.
func TestFtimeCountsFromBoot(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		t.Skip("no boot clock")
	}
	ctx := newTestExecution()
	for _, clock := range []int64{0, 1, 2} {
		arg := []types.Value{types.NewInt(clock)}
		first, second := admitTestBuiltin("ftime", ctx, arg), admitTestBuiltin("ftime", ctx, arg)
		if !first.IsNormal() || first.Val.Float() < 30 || second.Val.Float() < first.Val.Float() {
			t.Errorf("ftime(%d) = %+v then %+v, want seconds since boot", clock, first, second)
		}
	}
}
