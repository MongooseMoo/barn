package vm

import (
	"testing"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestListRangeAndLiteralValues(t *testing.T) {
	for _, tc := range []struct{ name, program, want string }{
		{"slice", `l = {1, 2, 3, 4}; return {l[2..3], l[3..2]};`, "{{2, 3}, {}}"},
		{"replacement", `l = {1, 2, 3, 4}; prior = l; l[2..3] = {9, 8}; return {l, prior};`, "{{1, 9, 8, 4}, {1, 2, 3, 4}}"},
		{"past end", `l = {1, 2, 3}; l[2..4] = {9}; return l;`, "{1, 9}"},
		{"insert", `l = {1, 2, 3}; l[2..1] = {9}; return l;`, "{1, 9, 2, 3}"},
		{"overlapping retained regions", `l = {1, 2, 3}; l[3..1] = {9}; return l;`, "{1, 2, 9, 2, 3}"},
		{"delete", `l = {1, 2, 3}; l[1..9] = {}; return l;`, "{}"},
		{"append to aliased singleton", `one = {1}; return {{@one, 2}, {@one, 3}, one};`, "{{1, 2}, {1, 3}, {1}}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := runBytecodeProgram(t, tc.program, nil, nil)
			if result.Flow != types.FlowReturn || result.Val.String() != tc.want {
				t.Fatalf("result = %+v, want %s", result, tc.want)
			}
		})
	}
}

func TestListRangeAssignmentRetainsByteQuota(t *testing.T) {
	for _, limit := range []int{79, 80} {
		ctx := task.NewContext()
		ctx.PendingEffects = []task.PendingEffect{{
			Kind: task.PendingEffectServerOptions,
			ServerOptions: &task.PendingServerOptions{
				MaxListValueBytes:  limit,
				MaxConcatCatchable: true,
			},
		}}
		result := runBytecodeProgram(t, `l = {1, 2}; l[2..1] = {3}; return l;`, nil, ctx)
		if limit == 79 {
			requireError(t, result, types.E_QUOTA)
		} else if result.Flow != types.FlowReturn || result.Val.String() != "{1, 3, 2}" {
			t.Fatalf("result at limit %d = %+v, want {1, 3, 2}", limit, result)
		}
	}
}

func TestListRangeTailPreservesCheckpointAliases(t *testing.T) {
	source := `l = {1, 2, 3, 4}; lo = 5; hi = 4; old = l;
		l[lo..hi] = {7, 8}; suspend(0);
		lo = 7; hi = 6; alias = l; l[lo..hi] = {9, 10};
		alias[lo..hi] = {11, 12}; return {l, alias, old};`
	difference, skip := checkpointResumeDifference(t, source, checkpointSuspendedVM, sourceFuzzTicks, false)
	if skip != "" || difference != "" {
		t.Fatalf("tail assignment checkpoint difference %q, skip %q", difference, skip)
	}
}

func BenchmarkVMListRanges(b *testing.B) {
	runVMBench(b, []struct{ name, code string }{
		{"slice_medium_10k", "l = {}; for i in [1..200]; l = {@l, i}; endfor; for i in [1..10000]; x = l[51..150]; endfor; return x[1];"},
		{"assign_medium_10k", "l = {}; for i in [1..200]; l = {@l, i}; endfor; for i in [1..10000]; l[51..52] = {i, i}; endfor; return l[51];"},
		{"assign_large_2k", "l = {}; for i in [1..1000]; l = {@l, i}; endfor; for i in [1..2000]; l[501..502] = {i, i}; endfor; return l[501];"},
		{"literal_pair_100k", "for i in [1..100000]; l = {i, i}; endfor; return l[1];"},
		{"literal_five_100k", "for i in [1..100000]; l = {i, i, i, i, i}; endfor; return l[1];"},
	})
}

func BenchmarkVMReplaceSmallListRange(b *testing.B) {
	runVMBench(b, []struct{ name, code string }{
		{"singleton_100k", "base = {1, 2, 3}; for i in [1..100000]; l = base; l[2..3] = {}; endfor; return l[1];"},
		{"pair_100k", "base = {1, 2, 3}; for i in [1..100000]; l = base; l[2..3] = {i}; endfor; return l[2];"},
	})
}
