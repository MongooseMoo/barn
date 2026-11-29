package engine

import (
	"testing"

	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/types"
)

// A StoreTxn has no finalizer backstop (issue #1260): a snapshot the runtime
// drops without Release pins the history floor for the life of the store. Each
// way a task slice can end must leave no read timestamp registered.
func TestRunTaskLeavesNoReadTransactionRegistered(t *testing.T) {
	cases := []struct {
		name string
		code string
		flow types.ControlFlow
	}{
		{"return", `return #0.read_value;`, types.FlowReturn},
		{"write and return", `#0.write_value = 7; return #0.write_value;`, types.FlowReturn},
		{"exception", `#0.write_value = 8; raise(E_PERM);`, types.FlowException},
		{"suspend", `suspend(0); return 1;`, types.FlowSuspend},
		{"write and suspend", `#0.write_value = 9; suspend(0); return 1;`, types.FlowSuspend},
		{"fork", `fork (0) #0.write_value = 10; endfork return 1;`, types.FlowReturn},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newBoundaryTestStore(t)
			s := newRuntimeWithWorkerCount(store, config.Options{}, 1)
			defer s.Stop()
			ticks, seconds := foregroundTaskLimits(newTestRegistry())
			queued := NewTaskFull(int64(4100+i), 0, compileTestProgram(t, s.registry, tc.code), ticks, seconds)
			queued.Context.IsWizard = true
			if err := s.runTask(queued); err != nil {
				t.Fatalf("runTask: %v", err)
			}
			if queued.Result.Flow != tc.flow {
				t.Fatalf("result = %+v, want flow %v", queued.Result, tc.flow)
			}
			if readers := store.ActiveReadTransactions(); readers != 0 {
				t.Fatalf("read transactions registered after the slice = %d, want 0", readers)
			}
		})
	}
}
