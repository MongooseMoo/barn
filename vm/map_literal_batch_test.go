package vm

import (
	"testing"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestBatchMapLiteralMatchesSteppedBytecode(t *testing.T) {
	tests := []struct {
		name   string
		source string
		want   string
	}{
		{
			"bound operands and duplicate keys",
			`a = "a"; n = 4; return [a -> n, "B" -> 2, "A" -> 3];`,
			`["A" -> 3, "B" -> 2]`,
		},
		{
			"value before key and pairs in order",
			`n = 0; return [(n = n + 1) -> (n = n + 1), (n = n + 1) -> (n = n + 1)];`,
			`[2 -> 1, 4 -> 3]`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fast, stepped := runFast(t, tt.source), runStepped(t, tt.source)
			if fast.flow != types.FlowReturn || fast.val.String() != tt.want {
				t.Fatalf("result = %+v, want %s", fast, tt.want)
			}
			if fast.ticks != stepped.ticks {
				t.Fatalf("fast ticks = %d, stepped ticks = %d", fast.ticks, stepped.ticks)
			}
		})
	}
}

func TestBatchMapLiteralPreservesOversizedDuplicatePrefix(t *testing.T) {
	ctx := task.NewContext()
	ctx.PendingEffects = []task.PendingEffect{{
		Kind: task.PendingEffectServerOptions,
		ServerOptions: &task.PendingServerOptions{
			MaxMapValueBytes:   types.ValueBytes(types.NewMap([][2]types.Value{{types.NewInt(1), types.NewInt(2)}})),
			MaxConcatCatchable: true,
		},
	}}
	result := runBytecodeProgram(t, `v = "larger than the final integer"; return [1 -> v, 1 -> 2];`, nil, ctx)
	requireError(t, result, types.E_QUOTA)
}

func TestBatchMapLiteralStopsAtInvalidKey(t *testing.T) {
	result := runBytecodeProgram(t,
		`key = {}; n = 0; try return [1 -> 2, key -> 3, 4 -> (n = 5)]; except (E_TYPE) return n; endtry`, nil, nil)
	requireInt(t, result, 0)
}

func TestBatchMapLiteralSuspendedCheckpoint(t *testing.T) {
	registry := newCheckpointResumeRegistry(t)
	program, diagnostics := registry.Compiler().CompileMOO([]string{
		`return [1 -> "first", 2 -> suspend(0), 3 -> "last"];`,
	})
	if len(diagnostics) != 0 {
		t.Fatalf("compile failed: %v", diagnostics)
	}
	if err := bytecode.VerifyProgram(program); err != nil {
		t.Fatal(err)
	}
	lane, _, suspends := runCheckpointResumeCase(t, registry, program, checkpointSuspendedVMInBarnForm, 100000, false)
	if suspends != 1 || len(lane) == 0 {
		t.Fatalf("checkpoint suspends = %d, results = %+v", suspends, lane)
	}
	last := lane[len(lane)-1]
	if want := `[1 -> "first", 2 -> 0, 3 -> "last"]`; last.Flow != types.FlowReturn || last.Val.String() != want {
		t.Fatalf("resumed result = %+v, want %s", last, want)
	}
}
