package vm

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestCaughtErrorRecordsDiscardedStackFinalization(t *testing.T) {
	for _, tc := range []struct {
		name   string
		source []string
		want   types.TypeCode
	}{
		{
			name: "anonymous into except",
			source: []string{
				`try`,
				`  discarded = {create(#2, #2, 1), 1 / 0};`,
				`except (E_DIV)`,
				`  return 7;`,
				`endtry`,
			},
			want: types.TYPE_ANON,
		},
		{
			name: "waif into finally",
			source: []string{
				`class = create(#2);`,
				`add_verb(class, {#2, "rxd", "make"}, {"this", "none", "this"});`,
				`set_verb_code(class, "make", {"return new_waif();"});`,
				`try`,
				`  try`,
				`    discarded = {class:make(), 1 / 0};`,
				`  finally`,
				`    finished = 7;`,
				`  endtry`,
				`except (E_DIV)`,
				`  return finished;`,
				`endtry`,
			},
			want: types.TYPE_WAIF,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry := BuildVMRegistry()
			program, diagnostics := registry.Compiler().CompileMOO(tc.source)
			if len(diagnostics) != 0 {
				t.Fatalf("compile failed: %v", diagnostics)
			}
			machine := newSourceFuzzVM(newCheckpointResumeStore(t), newTestSession(registry), 1, defaultTickLimit)
			runAs(machine, 2, true)
			result := machine.Run(program)
			if result.Flow != types.FlowReturn || !result.Val.Equal(types.NewInt(7)) {
				t.Fatalf("result = %+v, want return 7", result)
			}
			pending := machine.PendingFinalizations
			if len(pending) != 1 || pending[0].Type() != tc.want {
				t.Fatalf("pending finalizations = %v, want one value of type %v", pending, tc.want)
			}
			if tc.want == types.TYPE_WAIF {
				assertValuesEqual(t, "pending WAIFs", machine.PendingWaifs, pending)
			}
		})
	}
}
