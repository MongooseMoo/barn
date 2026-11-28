package vm

import (
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestLocalOverwriteRecordsFinalization(t *testing.T) {
	waif := types.NewWaif(1, 1)
	anon := types.NewAnon(2)
	for _, overwrite := range []struct {
		name       string
		code       string
		collection bool
	}{
		{"index", "x[1] = 0; return x[1];", true},
		{"range", "x[1..1] = {}; return length(x);", true},
		{"except", "try; raise(E_DIV); except x (E_DIV); return x[1] != E_DIV; endtry; return 1;", false},
	} {
		t.Run(overwrite.name, func(t *testing.T) {
			for _, candidate := range []struct {
				name  string
				value types.Value
			}{
				{"waif", waif},
				{"anonymous", anon},
			} {
				t.Run(candidate.name, func(t *testing.T) {
					machine, compile := newParityVM(t)
					program := compile(overwrite.code)
					slot := slices.Index(program.VarNames, "x")
					if slot < 0 {
						t.Fatal("compiled program is missing local x")
					}
					frame := machine.PrepareVerbFrame(program, 0, 0, 0, "test", 0, nil)
					if machine.CurrentFrame() != frame {
						t.Fatal("prepared frame is not active")
					}
					frame.Locals[slot] = candidate.value
					if overwrite.collection {
						frame.Locals[slot] = types.NewList([]types.Value{candidate.value})
					}

					result := machine.ExecuteLoop()
					if result.Flow != types.FlowReturn || !result.Val.Equal(types.NewInt(0)) {
						t.Fatalf("overwrite result = %+v, want return 0", result)
					}
					if len(machine.PendingFinalizations) != 1 || !machine.PendingFinalizations[0].Equal(candidate.value) {
						t.Errorf("pending finalizations = %v, want [%v]", machine.PendingFinalizations, candidate.value)
					}
					if candidate.value.Type() == types.TYPE_WAIF &&
						(len(machine.PendingWaifs) != 1 || !machine.PendingWaifs[0].Equal(waif)) {
						t.Errorf("pending WAIFs = %v, want [%v]", machine.PendingWaifs, waif)
					}
				})
			}
		})
	}
}
