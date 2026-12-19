package builtins

import (
	"testing"

	"github.com/MongooseMoo/barn/internal/replay"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// ReadyBuiltin hands the VM a builtin's implementation only when
// CallByIDWithExecution would run it at once. Every call that dispatch handles
// in another way (unknown ID, foreign execution, protected redirect, replay
// tape, argument error) must get nil so it still goes through dispatch.
func TestReadyBuiltinDeclinesWhatDispatchHandles(t *testing.T) {
	r := NewRegistry()
	s := NewSession(r, NoHost())
	id := func(name string) int {
		t.Helper()
		got, ok := r.GetID(name)
		if !ok {
			t.Fatalf("%s not registered", name)
		}
		return got
	}
	taskID, sqliteClose, abs := id("task_id"), id("sqlite_close"), id("abs")

	ctx := newTestExecutionForSession(s)
	if s.ReadyBuiltin(taskID, ctx, nil) == nil {
		t.Fatal("task_id() not ready")
	}
	for _, bad := range []int{-1, len(r.entries), 1 << 30} {
		if s.ReadyBuiltin(bad, ctx, nil) != nil {
			t.Fatalf("ReadyBuiltin(%d) ready, want nil (E_VERBNF)", bad)
		}
	}
	if s.ReadyBuiltin(taskID, nil, nil) != nil {
		t.Fatal("nil execution ready")
	}
	if other := newTestExecutionForSession(NewSession(r, NoHost())); s.ReadyBuiltin(taskID, other, nil) != nil {
		t.Fatal("another session's execution ready, want nil (E_INVARG)")
	}

	// Argument count and type errors: a count-only signature and a typed one.
	if s.ReadyBuiltin(taskID, ctx, []types.Value{types.NewInt(1)}) != nil {
		t.Fatal("task_id(1) ready, want nil (E_ARGS)")
	}
	if s.ReadyBuiltin(sqliteClose, ctx, []types.Value{types.NewStr("x")}) != nil {
		t.Fatal("sqlite_close(\"x\") ready, want nil (E_TYPE)")
	}
	if s.ReadyBuiltin(sqliteClose, ctx, []types.Value{types.NewInt(1)}) == nil {
		t.Fatal("sqlite_close(1) not ready")
	}

	// A replay tape records or plays back the call.
	ctx.ReplayTape = new(replay.Tape)
	if s.ReadyBuiltin(taskID, ctx, nil) != nil {
		t.Fatal("call under a replay tape ready, want nil")
	}
	ctx.ReplayTape = nil

	// A task's own reloaded protected set redirects a call from this != #0.
	args := []types.Value{types.NewInt(-5)}
	ctx.ThisObj = types.ObjID(1)
	ctx.ServerOptions = &task.PendingServerOptions{ProtectedBuiltins: map[string]bool{"abs": true}}
	if s.ReadyBuiltin(abs, ctx, args) != nil {
		t.Fatal("abs protected by the task's set ready, want nil (redirect)")
	}
	ctx.ServerOptions = nil
	if s.ReadyBuiltin(abs, ctx, args) == nil {
		t.Fatal("unprotected abs not ready")
	}

	// The session's protected set redirects from this != #0 but not from #0.
	store := protectBuiltinViaStore(t, s, "abs")
	ctx.Store = store
	ctx.StoreTxn = nil
	if s.ReadyBuiltin(abs, ctx, args) != nil {
		t.Fatal("protected abs from #1 ready, want nil (redirect)")
	}
	ctx.ThisObj = types.ObjID(0)
	ctx.ThisValue = types.NewObj(0)
	if s.ReadyBuiltin(abs, ctx, args) == nil {
		t.Fatal("protected abs from #0 not ready")
	}
}
