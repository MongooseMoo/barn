package types

import (
	"math"
	"strconv"
	"testing"
)

func TestListSharedStringWindows(t *testing.T) {
	s := "Prefix"
	for _, tc := range []struct {
		a, b Value
		want bool
	}{
		{NewStr(s), NewStr(s[:3]), false},
		{NewStr(s), NewStr("PREFIX"), true},
		{NewStr(""), NewInt(0), false},
		{NewFloat(math.NaN()), NewFloat(math.NaN()), false},
	} {
		head := NewStr("a").StrAppend(NewStr("b"))
		if got := NewList2(head, tc.a).Equal(NewList2(head, tc.b)); got != tc.want {
			t.Errorf("got %v, want %v", got, tc.want)
		}
	}
}

func BenchmarkListSharedStringPrefix(b *testing.B) {
	values := make([]Value, 512)
	for i := range values {
		values[i] = NewStr("item" + strconv.Itoa(i+1))
	}
	left := NewList(values)
	right := left.Set(512, NewStr("x"))
	for b.Loop() {
		left.Equal(right)
	}
}
