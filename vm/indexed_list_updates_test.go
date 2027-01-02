package vm

import (
	"fmt"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestIndexedListUpdatesPreserveAliasesAcrossCheckpoint(t *testing.T) {
	for _, n := range []int{128, 256} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			source := fmt.Sprintf(`
l = {};
for i in [1..%[1]d]; l = {@l, i}; endfor;
original = l;
l[9] = 1000;
branch = l;
suspend(0);
l[9] = 2000;
l[16] = 8000;
branch[9] = 3000;
text = branch;
text[9] = "box";
return {original[9], original[16], l[9], l[16], branch[9], branch[16], text[9], text[16], l[8..10]};`, n)
			registry := newCheckpointResumeRegistry(t)
			program, diagnostics := registry.Compiler().CompileMOO(strings.Split(source, "\n"))
			if len(diagnostics) != 0 {
				t.Fatal(diagnostics)
			}
			results, _, checkpoints := runCheckpointResumeCase(t, registry, program, checkpointSuspendedVM, 4096, true)
			const want = `{9, 16, 2000, 8000, 3000, 16, "box", 16, {8, 2000, 10}}`
			if checkpoints != 1 || len(results) != 1 || results[0].Flow != types.FlowReturn || results[0].Val.String() != want {
				t.Fatalf("%d checkpoints, results %v; want one checkpoint and %s", checkpoints, results, want)
			}
		})
	}
}

func TestIndexedListUpdatesPreserveQuotaAndArgumentSize(t *testing.T) {
	for _, n := range []int{128, 256} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			source := fmt.Sprintf(`
l = {};
for i in [1..%[1]d]; l = {@l, i}; endfor;
l[2] = 99;
before = value_bytes(l);
try l[2] = "123456789";
except (E_QUOTA) return {l[2], before, value_bytes(l)};
endtry;
return 0;`, n)
			base := make([]types.Value, n)
			for i := range base {
				base[i] = types.NewInt(int64(i + 1))
			}
			bytes := types.ValueBytes(types.NewList(base))
			ctx := task.NewContext()
			ctx.PendingEffects = []task.PendingEffect{{
				Kind: task.PendingEffectServerOptions,
				ServerOptions: &task.PendingServerOptions{
					MaxListValueBytes: bytes, MaxConcatCatchable: true,
				},
			}}
			result := runBytecodeProgram(t, source, nil, ctx)
			want := types.NewList([]types.Value{types.NewInt(99), types.NewInt(int64(bytes)), types.NewInt(int64(bytes))})
			if result.Flow != types.FlowReturn || !result.Val.Equal(want) {
				t.Fatalf("quota result %+v, want %v", result, want)
			}
		})
	}
}

func TestIndexedListUpdatesReachIterationAndSequenceConsumers(t *testing.T) {
	for _, n := range []int{128, 256} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			source := fmt.Sprintf(`
l = {};
for i in [1..%[1]d]; l = {@l, i}; endfor;
l[1] = 2;
sum = 0;
for value in (l); sum = sum + value; endfor;
distinct = unique(l);
appended = {@l, 999};
joined = {@l, @{1000, 1001}};
rev = reverse(l);
{head, @rest} = l;
return {rev[1],head,length(rest),distinct[1], distinct[2], length(distinct), sum, appended[1], appended[$], joined[1], joined[$], l == joined[1..%[1]d], l[1]};`, n)
			result := runBytecodeProgram(t, source, nil, nil)
			want := fmt.Sprintf(`{%d, 2, %d, 2, 3, %d, %d, 2, 999, 2, 1001, 1, 2}`, n, n-1, n-1, n*(n+1)/2+1)
			if result.Flow != types.FlowReturn || result.Val.String() != want {
				t.Fatalf("consumers returned %+v, want %s", result, want)
			}
		})
	}
}

func BenchmarkIndexedAndAppendedSourceLists(b *testing.B) {
	runVMBench(b, []struct{ name, code string }{
		{"assign128", `l={}; for x in [1..128] l={@l,x}; endfor for i in [1..200] v=l[1]=i; endfor return {v,l[1]};`},
		{"batch128", `l={}; for x in [1..128] l={@l,x}; endfor for i in [1..200] l[1]=i; endfor return l[1];`},
		{"listset128", `l={}; for x in [1..128] l={@l,x}; endfor for i in [1..200] l=listset(l,i,2); endfor return l[2];`},
		{"append256", `l = {}; for i in [1..256]; l = {@l, i}; endfor; return length(l);`},
		{"append2048", `l = {}; for i in [1..2048]; l = {@l, i}; endfor; return length(l);`},
		{"build256_no_sets", `l = {}; for i in [1..256]; l = {@l, i}; endfor; for i in [1..256]; x = l[i]; endfor; return x;`},
		{"build2048_no_sets", `l = {}; for i in [1..2048]; l = {@l, i}; endfor; for i in [1..2048]; x = l[i]; endfor; return x;`},
		{"build256_and_set256", `l = {}; for i in [1..256]; l = {@l, i}; endfor; for i in [1..256]; l[i] = i + 10000; endfor; return l[256];`},
		{"build2048_and_set2048", `l = {}; for i in [1..2048]; l = {@l, i}; endfor; for i in [1..2048]; l[i] = i + 10000; endfor; return l[2048];`},
		{"set2048_read_and_materialize", `l = {}; for i in [1..2048]; l = {@l, i}; endfor; sum = 0; for i in [1..2048]; l[i] = i + 10000; sum = sum + l[i]; endfor; return {sum, l[1..2048]};`},
		{"set_pair10000", `l = {0, 1}; for i in [1..10000]; l[1] = i; endfor; return l[1];`},
	})
}
