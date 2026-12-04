package vm

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestNonDebugReadAndCallErrorsPreserveListOperands(t *testing.T) {
	for _, expression := range []string{`#0.(name)`, `#0:(name)(4, 5)`, `#0:(name)(@{4, 5})`, `#0:unused(@5)`} {
		t.Run(expression, func(t *testing.T) {
			machine, compile := newParityVM(t)
			program := compile(`name = 1; return {8, ` + expression + `, 9};`)
			frame := machine.PrepareVerbFrame(program, 0, 0, 0, "test", 0, nil)
			if machine.CurrentFrame() != frame {
				t.Fatal("test frame is not active")
			}
			frame.VerbDebug = false
			want := types.NewList([]types.Value{types.NewInt(8), types.NewErr(types.E_TYPE), types.NewInt(9)})
			if result := machine.ExecuteLoop(); result.Flow != types.FlowReturn || !result.Val.Equal(want) {
				t.Fatalf("non-debug expression returned %v, want %v", result.Val, want)
			}
		})
	}
}
