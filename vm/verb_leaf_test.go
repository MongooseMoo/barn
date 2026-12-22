package vm

import (
	"testing"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/coverage"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func leafVM(t *testing.T, body, caller string) (*VM, *bytecode.Program) {
	t.Helper()
	m, compile := newParityVM(t)
	m.Store = newBytecodeVerbStore()
	verb := dbstore.NewVerb([]string{"leaf"}, 0, dbstore.VerbExecute|dbstore.VerbDebug, dbstore.VerbArgs{}, []string{body})
	if _, ec := m.Store.AddVerb(0, verb); ec != types.E_NONE {
		t.Fatal(ec)
	}
	return m, compile(caller)
}

// Recording forces generic execution, including a full activation for the
// callee. Compare against it even when an expression fails partway through.
func TestVerbLeafParity(t *testing.T) {
	const branch = "if (args[1] < 0) return 0; endif return args[1];"
	for _, tc := range []struct {
		name, body, caller string
		direct             bool
	}{
		{"literal", "return 17;", "return #0:leaf();", true},
		{"receiver", "return this;", "return #0:leaf();", true},
		{"splice", "return args[2];", "return #0:leaf(@{1, 2});", true},
		{"computed", "return args[1];", `n = "leaf"; return #0:(n)("ok");`, true},
		{"arithmetic", "return args[1] * 3 + args[2];", "return 5 + #0:leaf(7, 11);", true},
		{"taken", branch, "return #0:leaf(9);", true},
		{"untaken", branch, "return #0:leaf(-9);", true},
		{"div_zero", "return args[1] / args[2];", "return #0:leaf(5, 0);", false},
		{"bounds", "return args[1] + args[2];", "return #0:leaf(1);", false},
		{"strings", "return args[1] + args[2];", `return #0:leaf("a", "b");`, false},
		{"whole_args", "return args;", "return #0:leaf(5);", false},
		{"nested", "return this:test_return();", "return #0:leaf();", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, prog := leafVM(t, tc.body, tc.caller)
			got := m.Run(prog)
			ref, _ := leafVM(t, tc.body, tc.caller)
			var registry coverage.Registry
			ref.Context.Coverage, _ = registry.Start(1)
			want := ref.Run(prog)
			report, ec := registry.Stop(1, ref.Context.Coverage)
			if lines, ok := report.MapGet(types.NewStr("#0:leaf")); ec != types.E_NONE || !ok || lines.Len() == 0 {
				t.Fatalf("missing callee coverage: %v %v", report, ec)
			}
			if got.Flow != want.Flow || got.Error != want.Error || got.Reason != want.Reason ||
				!got.Val.Equal(want.Val) || m.Ticks != ref.Ticks || m.SP != ref.SP {
				t.Fatalf("got %+v ticks=%d sp=%d, want %+v ticks=%d sp=%d", got, m.Ticks, m.SP, want, ref.Ticks, ref.SP)
			}
			if tc.direct && len(m.framePool) != 1 {
				t.Fatalf("expected only the root frame, got %d frames", len(m.framePool))
			}
			if got.Flow == types.FlowException && (len(got.CallStack) != 2 || got.CallStack[1].Verb != "leaf") {
				t.Fatalf("lost failing activation: %+v", got.CallStack)
			}
		})
	}
}

func TestVerbLeafFinalization(t *testing.T) {
	for _, root := range []types.Value{types.NewAnon(2), types.NewWaif(1, 1)} {
		m, prog := leafVM(t, "return 17;", "return #0:leaf(x);")
		m.beginProgram(prog)
		SetLocalByName(m.CurrentFrame(), prog, "x", root)
		got := m.ExecuteLoop()
		if got.Flow != types.FlowReturn || got.Val.Int() != 17 || len(m.framePool) != 2 {
			t.Fatalf("expected ordinary callee frame for %v, got %+v, frames=%d", root, got, len(m.framePool))
		}
		if len(m.PendingFinalizations) != 1 || !m.PendingFinalizations[0].Equal(root) {
			t.Fatalf("pending finalizations = %v, want [%v]", m.PendingFinalizations, root)
		}
	}
}

func TestVerbLeafBoundaries(t *testing.T) {
	newCall := func() (*VM, *bytecode.Program) {
		return leafVM(t, "return args[1] + 1;", "return #0:leaf(41);")
	}
	m, prog := newCall()
	m.beginProgram(prog)
	for len(m.Frames) == 1 {
		if err := m.Step(); err != nil {
			t.Fatal(err)
		}
	}
	if m.CurrentFrame().Verb != "leaf" || m.CurrentFrame().IP != 0 {
		t.Fatal("Step did not stop at callee entry")
	}
	callTicks := m.Ticks
	m, prog = newCall()
	m.Ticks = 1024 - callTicks - 1
	var sawLeaf bool
	m.Preempt = func(vm *VM) {
		sawLeaf = vm.CurrentFrame().Verb == "leaf" && len(vm.Task.GetCallStack()) == 1
	}
	if r := m.Run(prog); r.Flow != types.FlowReturn || r.Val.Int() != 42 || !sawLeaf {
		t.Fatalf("checkpoint saw callee=%v, result=%+v", sawLeaf, r)
	}
	m, prog = newCall()
	m.TickLimit = callTicks + 1
	if r := m.Run(prog); r.Error != types.E_MAXREC || len(r.CallStack) != 2 || r.CallStack[1].Verb != "leaf" {
		t.Fatalf("tick exhaustion: %+v", r)
	}
	m, prog = newCall()
	m.MaxStackDepth = 1
	if r := m.Run(prog); r.Error != types.E_MAXREC || r.Reason != types.ExceptionReasonFrameDepth {
		t.Fatalf("depth limit: %+v", r)
	}
}
