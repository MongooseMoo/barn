package vm

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestFoldedStringMembershipFindsFirstMatchingValue(t *testing.T) {
	code := `l = {7, "XXXXXXX~09", "xxxxxxx~09", "Item_499", "item_499", "xxxxxxxK"};
return {"xxxxxxx~09" in l, is_member("xxxxxxx~09", l, 0),
        is_member("xxxxxxx~09", l), "item_499" in l, is_member("item_499", l),
        "xxxxxxxK" in l, is_member("7", l, 0), 7 in l};`
	got := runBytecodeProgram(t, code, nil, nil)
	if got.Flow != types.FlowReturn || got.Val.String() != "{2, 2, 3, 4, 5, 6, 0, 1}" {
		t.Fatalf("membership result = %+v", got)
	}
}

func BenchmarkVMListMembership(b *testing.B) {
	runVMBench(b, []struct{ name, code string }{
		{"string_in", `l = {}; for i in [1..500]; l = {@l, tostr("item_", i)}; endfor; n = 0; for i in [1..5000]; n = n + ("item_499" in l); endfor; return n;`},
		{"string_member_folded", `l = {}; for i in [1..500]; l = {@l, tostr("item_", i)}; endfor; n = 0; for i in [1..5000]; n = n + is_member("Item_499", l, 0); endfor; return n;`},
		{"string_member_exact", `l = {}; for i in [1..500]; l = {@l, tostr("item_", i)}; endfor; n = 0; for i in [1..5000]; n = n + is_member("Item_499", l); endfor; return n;`},
		{"int_in", `l = {}; for i in [1..500]; l = {@l, i}; endfor; n = 0; for i in [1..10000]; n = n + (499 in l); endfor; return n;`},
	})
}
