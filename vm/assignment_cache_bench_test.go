package vm

import (
	"strings"
	"testing"
)

func BenchmarkAssignmentCaches(b *testing.B) {
	runVMBench(b, []struct{ name, code string }{
		{"ascii_index_100k", `s = "abcdefghijklmnopqrstuvwxyz"; for i in [1..100000] s[5] = "Z"; endfor return s;`},
		{"ascii_range_50k", `s = "abcdefghijklmnopqrstuvwxyz"; for i in [1..50000] s[5..10] = "ABCDEF"; endfor return s;`},
		{"unicode_index_100k", `s = "élève€abcdefghijklmnopqrstu"; for i in [1..100000] s[5] = "猫"; endfor return s;`},
		{"unicode_range_50k", `s = "élève€abcdefghijklmnopqrstu"; for i in [1..50000] s[5..10] = "猫€ABCD"; endfor return s;`},
		{"unicode_range_alternating", `s = "élève€abcdefghijklmnopqrstu"; for i in [1..25000] s[5..10] = "猫€ABCD"; s[5..10] = "e€abcd"; endfor return s;`},
		{"unicode_range_alternating_long", `s = "élève€abcdefghijklmnopqrstu` + strings.Repeat("猫", 1024) + `"; for i in [1..25000] s[5..10] = "猫€ABCD"; s[5..10] = "e€abcd"; endfor return s;`},
		{"scatter_basic_200k", `src = {1, 2, 3, 4, 5, 6, 7, 8}; for i in [1..200000] {a, b, ?c = 3, @rest} = src; endfor return rest;`},
		{"scatter_empty_rest_200k", `src = {1, 2}; for i in [1..200000] {a, b, @rest} = src; endfor return rest;`},
		{"scatter_default_200k", `for i in [1..200000] {a, ?b = i+1, ?c = i+2} = {1}; endfor return {a, b, c};`},
	})
}
