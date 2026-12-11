package vm

import (
	"testing"

	"github.com/MongooseMoo/barn/bytecode"
)

func TestFastRangeAddCommitsOnlyCompleteIterations(t *testing.T) {
	vm, compile := newParityVM(t)
	vm.beginProgram(compile("x = 0; for i in [1..20]; x = x + i; endfor; return x;"))
	frame := vm.CurrentFrame()
	for bytecode.OpCode(frame.Program.Code[frame.IP]) != bytecode.OP_FOR_RANGE_CHECK_WIDE {
		if err := vm.Step(); err != nil {
			t.Fatal(err)
		}
	}
	code, ip := frame.Program.Code, frame.IP
	vm.Ticks = 1019
	if !vm.fastRangeAdd(frame, code, ip) {
		t.Fatal("no complete iteration ran")
	}
	if vm.Ticks != 1022 || frame.IP != ip ||
		frame.Locals[code[ip+1]].Int() != 2 ||
		frame.Locals[code[ip+10]].Int() != 1 ||
		frame.Locals[code[ip+19]].Int() != 1 {
		t.Fatalf("iteration left ticks=%d ip=%d locals=%v", vm.Ticks, frame.IP, frame.Locals)
	}
	if vm.fastRangeAdd(frame, code, ip) || vm.Ticks != 1022 {
		t.Fatal("batch crossed the clock checkpoint")
	}
	vm.Ticks = 0
	vm.TickLimit = 3
	if vm.fastRangeAdd(frame, code, ip) || vm.Ticks != 0 {
		t.Fatal("batch crossed the tick limit")
	}
}
