package vm

import (
	"testing"

	"github.com/MongooseMoo/barn/bytecode"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestMultibyteAssignmentCache(t *testing.T) {
	result := runBytecodeProgram(t, `
		s = "a猫bç"; alias = s;
		s[2] = "é"; s[3..3] = "😀x"; s[5..3] = "€";
		return {s, length(s), s[5], alias};
	`, nil, nil)
	if result.Flow != types.FlowReturn || result.Val.String() != `{"aé😀x€xç", 7, "€", "a猫bç"}` {
		t.Fatalf("multibyte assignment = %+v", result)
	}
}

func TestStringAssignmentStillChecksByteQuota(t *testing.T) {
	for _, source := range []string{
		`s = "xy猫"; s[3] = "猫"; return s;`,
		`s = "xy猫"; s[3..3] = "猫"; return s;`,
		`s = "xyZ"; s[3..3] = "猫"; return s;`,
	} {
		for _, limit := range []int{4, 5} {
			ctx := task.NewContext()
			ctx.ServerOptions = &task.PendingServerOptions{MaxStringConcat: limit, MaxConcatCatchable: true}
			result := runBytecodeProgram(t, source, nil, ctx)
			if limit == 4 {
				requireError(t, result, types.E_QUOTA)
			} else if result.Flow != types.FlowReturn || result.Val.Str() != "xy猫" {
				t.Fatalf("assignment %q with limit %d: %+v", source, limit, result)
			}
		}
	}
}

func TestScatterRestFinalizationState(t *testing.T) {
	store := dbstore.NewStore()
	if err := store.Add(testObject(4, true)); err != nil {
		t.Fatal(err)
	}
	frame := &StackFrame{Program: &bytecode.Program{Code: []byte{
		byte(bytecode.OP_SCATTER), 2, 1, 2, 0, 0, 1, 0,
	}}, Locals: make([]types.Value, 2), IP: 1}
	machine := NewVM(store, newTestSession(BuildVMRegistry()))
	machine.pushFrame(frame)
	if machine.CurrentFrame() != frame {
		t.Fatal("frame installation failed")
	}
	scatter := func(source types.Value) types.Value {
		t.Helper()
		frame.IP = 1
		machine.Push(source)
		if err := machine.Execute(bytecode.OP_SCATTER); err != nil {
			t.Fatal(err)
		}
		return frame.Locals[1]
	}
	number := types.NewInt(7)
	plain := types.NewList([]types.Value{number, number, number, number})
	if rest := scatter(plain); rest.Len() != 3 || rest.CouldHoldFinalizable() {
		t.Fatalf("cold clean rest did not retain its resolved proof: %v", rest)
	}
	if plain.MayHoldFinalizable() {
		t.Fatal("plain source unexpectedly finalizable")
	}
	if rest := scatter(plain); rest.Len() != 3 || rest.CouldHoldFinalizable() {
		t.Fatalf("clean rest did not inherit the source proof: %v", rest)
	}
	anon := types.NewAnon(4)
	source := types.NewList([]types.Value{number, types.NewList([]types.Value{anon})})
	if rest := scatter(source); !rest.MayHoldFinalizable() {
		t.Fatal("rest lost its nested anonymous object")
	}
	if rest := scatter(types.NewList([]types.Value{number})); rest.Len() != 0 || rest.CouldHoldFinalizable() {
		t.Fatalf("empty rest = %v", rest)
	}
	if len(machine.PendingFinalizations) != 1 || !machine.PendingFinalizations[0].Equal(anon) {
		t.Fatalf("replacing rest queued %v, want %v", machine.PendingFinalizations, anon)
	}
}
