package vm

import (
	"math"
	"testing"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/types"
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

func TestFastRangeAddIntegerBatches(t *testing.T) {
	for _, operand := range []string{"i", "3", "k"} {
		m, f := startRegisterLoop(t, "k=9223372036854775807; x=0; for i in [1..10] x=x+"+operand+"; endfor return x;")
		code, ip := f.Program.Code, f.IP
		next, end, visible, dst := code[ip+1], code[ip+2], code[ip+10], code[ip+19]
		var loop registerLoop
		for _, bounds := range [][2]int64{
			{math.MinInt64, math.MaxInt64 - 1}, {-170, 170}, {-1, -1},
			{1, 340}, {1, 342}, {math.MaxInt64 - 4, math.MaxInt64 - 1},
			{1, 0}, {math.MaxInt64 - 1, math.MaxInt64},
		} {
			for offset := int64(0); offset < 1024; offset++ {
				start, bound := bounds[0], bounds[1]
				// Execute the original scalar additions until the next
				// complete iteration would reach a checkpoint.
				want, last := int64(math.MaxInt64), int64(17)
				cursor, ticks := start, offset
				for bound != math.MaxInt64 && cursor <= bound && ticks+3 < 1024 {
					switch operand {
					case "i":
						want += cursor
					case "3":
						want += 3
					case "k":
						want += math.MaxInt64
					}
					last = cursor
					cursor++
					ticks += 3
				}
				for _, derived := range []bool{false, true} {
					if derived && start == bound {
						// The register interpreter leaves a single iteration to dispatch.
						continue
					}
					m.Ticks = offset
					f.Locals[next], f.Locals[end] = types.NewInt(start), types.NewInt(bound)
					f.Locals[visible], f.Locals[dst] = types.NewInt(17), types.NewInt(math.MaxInt64)
					var ok bool
					if derived {
						loop.run(m, f, ip)
						ok = m.Ticks != offset
					} else {
						ok = m.fastRangeAdd(f, code, ip)
					}
					if ok != (ticks != offset) || m.Ticks != ticks || f.IP != ip ||
						f.Locals[next].Int() != cursor || f.Locals[end].Int() != bound ||
						f.Locals[visible].Int() != last || f.Locals[dst].Int() != want {
						t.Fatalf("derived=%t operand %s bounds %v offset %d: ran=%t ticks=%d next=%d visible=%d sum=%d, want ticks=%d next=%d visible=%d sum=%d",
							derived, operand, bounds, offset, ok, m.Ticks, f.Locals[next].Int(), f.Locals[visible].Int(), f.Locals[dst].Int(), ticks, cursor, last, want)
					}
				}
			}
		}
	}
}

func TestFastRangeAddWorkloads(t *testing.T) {
	want := map[string]int64{"int_arith_1M": 500000500000, "nested_1k": 1000000, "while_lt_1M": 1000000}
	for _, w := range vmBenchWorkloads {
		if value, ok := want[w.name]; ok {
			got := runFast(t, w.code)
			if got.flow != types.FlowReturn || !got.val.Equal(types.NewInt(value)) {
				t.Fatalf("%s: got %v flow %v, want %d", w.name, got.val, got.flow, value)
			}
			delete(want, w.name)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing benchmark workloads: %v", want)
	}
}
