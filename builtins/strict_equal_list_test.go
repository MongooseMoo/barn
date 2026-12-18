package builtins

import (
	"math"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestStrictEqualSameListCachesSelfComparison(t *testing.T) {
	values := make([]types.Value, 100)
	for i := range values {
		values[i] = types.NewInt(int64(i))
	}
	list := types.NewList(values)
	for attempt := 1; attempt <= 2; attempt++ {
		if !strictEqual(list, list) {
			t.Fatalf("list does not compare equal to itself on comparison %d", attempt)
		}
	}
	if !list.StrictSelfEqualProven() {
		t.Fatal("successful self-comparison was not cached")
	}
	if list.MayHoldFinalizable() {
		t.Fatal("self-comparison proof changed the finalizable state")
	}
	if other := types.NewList(append(values[:99:99], types.NewInt(-1))); strictEqual(list, other) {
		t.Fatal("cached proof made a different list equal")
	}
}

func TestStrictEqualSameListWithNaNStaysUnequal(t *testing.T) {
	list := types.NewList([]types.Value{types.NewInt(1), types.NewFloat(math.NaN())})
	for attempt := 1; attempt <= 2; attempt++ {
		if strictEqual(list, list) {
			t.Fatalf("list holding NaN compared equal to itself on comparison %d", attempt)
		}
	}
}

func TestStrictEqualSameStringStorage(t *testing.T) {
	s := types.NewStr("The quick brown fox")
	if !strictEqual(s, s) || strictEqual(s, types.NewStr("the quick brown fox")) {
		t.Fatal("string equality changed")
	}
}
