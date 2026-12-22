package vm

import (
	"testing"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/types"
)

func TestFastFinallyDispatch(t *testing.T) {
	for _, op := range []bytecode.OpCode{bytecode.OP_TRY_FINALLY_WIDE, bytecode.OP_END_FINALLY_WIDE} {
		if fastKinds[op] == fkNone {
			t.Errorf("%v always takes generic dispatch", op)
		}
	}
}

func TestFastFinallyTickLimitPrecedesHandler(t *testing.T) {
	machine, prog := newTickTestVM(t, "try finally endtry")
	machine.TickLimit = 1
	requireExceptionReason(t, machine.Run(prog), types.ExceptionReasonTickBudget)
	if frame := machine.CurrentFrame(); frame == nil || len(frame.ExceptStack) != 0 {
		t.Fatal("expected the original frame without a finally handler at tick exhaustion")
	}
}

func TestFastFinallyNestedCleanup(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		want       int64
	}{
		{"outer handler", "try try finally endtry return 99; finally return 73; endtry", 73},
		{"pending return", "try return 73; finally try finally endtry endtry return 99;", 73},
		{"pending error", "try try raise(E_TYPE); finally try finally endtry endtry except (E_TYPE) return 73; endtry return 99;", 73},
		{"pending jump", "x = 0; for i in [1..2] try continue; finally try finally x = x + 1; endtry endtry x = 99; endfor return x;", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requireInt(t, runBytecodeProgram(t, tc.code, nil, nil), tc.want)
		})
	}
}
