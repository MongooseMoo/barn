package vm

import (
	"testing"

	"github.com/MongooseMoo/barn/bytecode"
	dbstore "github.com/MongooseMoo/barn/db/store"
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

func TestNonDebugInstructionResults(t *testing.T) {
	for _, tc := range []struct {
		name, source, want string
	}{
		{"dynamic property assignment", `n = 1; return {8, (#0.(n) = 3), 9};`, "{8, E_TYPE, 9}"},
		{"static property assignment", `return {8, (#0.missing = 3), 9};`, "{8, E_PROPNF, 9}"},
		{"indexed property writeback", `return {8, (#0.missing[1] = 3), 9};`, "{8, 3, 9}"},
		{"index assignment", `a = {11}; return {8, (a[2] = 4), a, 9};`, "{8, 4, E_RANGE, 9}"},
		{"range assignment", `b = {12}; return {8, (b[1.."x"] = {4}), b, 9};`, "{8, {4}, E_TYPE, 9}"},
		{"scatter type error", `c = 13; return {8, ({c} = 5), c, 9};`, "{8, E_TYPE, 13, 9}"},
		{"scatter count error skips defaults", `a = 11; b = 12; return {8, ({a, ?b = 99} = {}), a, b, 9};`, "{8, E_ARGS, 11, 12, 9}"},
		{"map literal", `return {8, ["a" -> 1, {2} -> 3, "d" -> 4], 9};`, "{8, E_TYPE, 9}"},
		{"invalid ranges", `r = {}; i = 17; for i in [1.."s"] r = {@r, 0}; endfor for j in [1..#2] r = {@r, 0}; endfor for j in [2..3] r = {@r, j}; endfor return {i, r};`, "{17, {2, 3}}"},
		{"raise value", `return {8, raise(42), raise("boom"), raise({1, 2}), raise(E_NONE), 9};`, `{8, 42, "boom", {1, 2}, E_NONE, 9}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			machine, compile := newParityVM(t)
			if err := machine.Store.Add(dbstore.NewObject(0, 0)); err != nil {
				t.Fatal(err)
			}
			frame := machine.PrepareVerbFrame(compile(tc.source), 0, 0, 0, "test", 0, nil)
			if machine.CurrentFrame() != frame {
				t.Fatal("test frame is not active")
			}
			frame.VerbDebug = false
			if result := machine.ExecuteLoop(); result.Flow != types.FlowReturn || result.Val.String() != tc.want {
				t.Fatalf("non-debug result = %v (flow %v), want %s", result.Val, result.Flow, tc.want)
			}
		})
	}
}

func TestNonDebugLegacyMapConsumesAllPairs(t *testing.T) {
	machine, _ := newParityVM(t)
	program := &bytecode.Program{
		Code: []byte{byte(bytecode.OP_MAKE_MAP), 2, byte(bytecode.OP_MAKE_LIST), 2, byte(bytecode.OP_RETURN)},
	}
	frame := machine.PrepareVerbFrame(program, 0, 0, 0, "test", 0, nil)
	if machine.CurrentFrame() != frame {
		t.Fatal("test frame is not active")
	}
	frame.VerbDebug = false
	for _, value := range []types.Value{types.NewInt(8), types.NewStr("a"), types.NewInt(1), types.NewEmptyList(), types.NewInt(3)} {
		machine.Push(value)
	}
	if result := machine.ExecuteLoop(); result.Flow != types.FlowReturn || result.Val.String() != "{8, E_TYPE}" {
		t.Fatalf("non-debug result = %v (flow %v), want {8, E_TYPE}", result.Val, result.Flow)
	}
}

func TestNonDebugWideIndexAssignmentResult(t *testing.T) {
	machine, _ := newParityVM(t)
	program := &bytecode.Program{
		NumLocals: 301,
		Code: []byte{
			byte(bytecode.OP_TICKS), 2, byte(bytecode.OP_WIDE_LOCALS), byte(bytecode.OP_INDEX_SET), 1, 44,
			byte(bytecode.OP_WIDE_LOCALS), byte(bytecode.OP_GET_VAR), 1, 44,
			byte(bytecode.OP_MAKE_LIST), 3, byte(bytecode.OP_RETURN),
		},
	}
	frame := machine.PrepareVerbFrame(program, 0, 0, 0, "test", 0, nil)
	if machine.CurrentFrame() != frame {
		t.Fatal("test frame is not active")
	}
	frame.VerbDebug = false
	frame.setLocal(300, types.NewSingletonList(types.NewInt(11)))
	for _, value := range []int64{8, 4, 4, 2} {
		machine.Push(types.NewInt(value))
	}
	if result := machine.ExecuteLoop(); result.Flow != types.FlowReturn || result.Val.String() != "{8, 4, E_RANGE}" {
		t.Fatalf("non-debug result = %v (flow %v), want {8, 4, E_RANGE}", result.Val, result.Flow)
	}
}

func TestNonDebugPropertyAssignmentResultInExtractedFork(t *testing.T) {
	machine, compile := newParityVM(t)
	if err := machine.Store.Add(dbstore.NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	fork := compile(`fork (0) return {8, (#0.missing = 3), 9}; endfork`).ExtractFork(1)
	if fork == nil {
		t.Fatal("missing compiled fork")
	}
	program := cloneProgram(fork)
	frame := machine.PrepareVerbFrame(&program, 0, 0, 0, "fork", 0, nil)
	if machine.CurrentFrame() != frame {
		t.Fatal("test frame is not active")
	}
	frame.VerbDebug = false
	if result := machine.ExecuteLoop(); result.Flow != types.FlowReturn || result.Val.String() != "{8, E_PROPNF, 9}" {
		t.Fatalf("non-debug result = %v (flow %v), want {8, E_PROPNF, 9}", result.Val, result.Flow)
	}
}
