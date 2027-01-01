package engine

import (
	"testing"
)

// An empty fork body has the line after its fork statement (decompile.cc
// find_line_number).
func TestQueuedEmptyForkLine(t *testing.T) {
	rt := NewRuntime(newBoundaryTestStore(t))
	t.Cleanup(rt.Stop)
	got := rt.EvalCommandOutput(0, `fork a (3600) endfork for i in [1..1] x = 1; fork b (3600) endfork x = 2; endfor r = {}; for q in (queued_tasks()) r = {@r, q[8]}; endfor kill_task(a); kill_task(b); return r;`)
	if got != "{1, {2, 6}}" {
		t.Errorf("empty fork lines = %s, want {1, {2, 6}}", got)
	}
}

// Toast reads the task number of these calls into a C int.
func TestTaskNumbersAreCInts(t *testing.T) {
	rt := NewRuntime(newBoundaryTestStore(t))
	t.Cleanup(rt.Stop)
	got := rt.EvalCommandOutput(0, `fork t (3600) endfork r = {}; for d in ({1, 4294967296, -4294967296}) r = {@r, `+"`kill_task(t + d) ! ANY'"+`}; if (d == 1) continue; endif break; endfor return r;`)
	if got != "{1, {E_INVARG, 0}}" {
		t.Errorf("kill_task past 32 bits = %s, want {1, {E_INVARG, 0}}", got)
	}
}
