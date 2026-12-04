package vm

import (
	"math"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestListRangeSuffixOffsetBounds(t *testing.T) {
	for _, tc := range []struct {
		end    int64
		length int
		want   int
	}{
		{math.MinInt64, 3, 0},
		{0, 3, 0},
		{1, 3, 1},
		{3, 3, 3},
		{4, 3, 3},
		{math.MaxInt64, 3, 3},
		{math.MaxInt64, 0, 0},
		{math.MaxInt64, math.MaxInt, math.MaxInt},
	} {
		if got := listRangeSuffixOffset(tc.end, tc.length); got != tc.want {
			t.Errorf("offset for end %d and length %d = %d, want %d", tc.end, tc.length, got, tc.want)
		}
	}
}

func TestListRangeAssignmentSuffixCopiesOnlyRetainedElements(t *testing.T) {
	for _, tc := range []struct {
		name, source, want string
	}{
		{"replace", "l = {1, 2, 3}; l[2..2] = {9}; return l;", "{1, 9, 3}"},
		{"insert", "l = {1, 2, 3}; l[2..1] = {9}; return l;", "{1, 9, 2, 3}"},
		{"delete", "l = {1, 2, 3}; l[2..2] = {}; return l;", "{1, 3}"},
		{"empty suffix", "l = {1, 2, 3}; l[2..4] = {9}; return l;", "{1, 9}"},
		{"empty base", "l = {}; l[1..0] = {9}; return l;", "{9}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := runBytecodeProgram(t, tc.source, nil, nil)
			if result.Flow != types.FlowReturn || result.Val.String() != tc.want {
				t.Fatalf("range assignment result = %v, want %s", result, tc.want)
			}
		})
	}
}
