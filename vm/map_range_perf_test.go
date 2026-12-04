package vm

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestMapRangeWorkloadRetainsIndependentMaps(t *testing.T) {
	program := `m = []; for i in [1..2000]; m[tostr("k", i)] = i; endfor;
prior = m; r = m["k100".."k105"]; m["k100"] = 88; r["k105"] = 99;
empty = []; return {length(r), length(m), prior["k100"], r["k100"], m["k100"],
                    prior["k105"], m["k105"], r["k105"], empty[^..$]};`
	result := runBytecodeProgram(t, program, nil, nil)
	if result.Flow != types.FlowReturn || result.Val.String() != "{56, 2000, 100, 100, 88, 105, 105, 99, []}" {
		t.Fatalf("map range result = %+v", result)
	}
}

func BenchmarkVMMapRanges(b *testing.B) {
	runVMBench(b, []struct{ name, code string }{
		{"markers_10k", `m = []; for i in [1..2000]; m[tostr("k", i)] = i; endfor; for i in [1..10000]; x = m[^]; y = m[$]; endfor; return {x, y};`},
		{"small_range_2k", `m = []; for i in [1..2000]; m[tostr("k", i)] = i; endfor; n = 0; for i in [1..2000]; n = n + length(m["k100".."k105"]); endfor; return n;`},
		{"point_read_2k", `m = []; for i in [1..2000]; m[tostr("k", i)] = i; endfor; n = 0; for i in [1..2000]; n = n + m["k105"]; endfor; return n;`},
	})
}
