package vm

import (
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/bytecode"
)

func TestFastRangeIndexUsesOnlyCompleteInBoundsIterations(t *testing.T) {
	list := strings.Repeat("7,", 999) + "8"
	vm, compile := newParityVM(t)
	vm.beginProgram(compile("l = {" + list + "}; x = 0; for i in [-1..1]; x = l[1 + (i % 1000)]; endfor; return x;"))
	frame := vm.CurrentFrame()
	for bytecode.OpCode(frame.Program.Code[frame.IP]) != bytecode.OP_FOR_RANGE_CHECK_WIDE {
		if err := vm.Step(); err != nil {
			t.Fatal(err)
		}
	}
	code, ip := frame.Program.Code, frame.IP
	vm.Ticks = 1018
	if !vm.fastRangeIndex(frame, code, ip) {
		t.Fatal("no complete iteration ran")
	}
	if vm.Ticks != 1023 || frame.IP != ip || frame.Locals[code[ip+1]].Int() != 0 ||
		frame.Locals[code[ip+10]].Int() != -1 || frame.Locals[code[ip+36]].Int() != 8 {
		t.Fatalf("iteration left ticks=%d ip=%d locals=%v", vm.Ticks, frame.IP, frame.Locals)
	}
	if vm.fastRangeIndex(frame, code, ip) || vm.Ticks != 1023 {
		t.Fatal("batch crossed the clock checkpoint")
	}
}
