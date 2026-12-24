package task

import (
	"testing"
	"time"

	"github.com/MongooseMoo/barn/types"
)

// MayHoldReadier lets the scheduler skip a scan of every task. It must be true
// whenever some task's readier is the receiver, through every way the
// relation is set, replaced and cleared.
func TestMayHoldReadierTracksReadierRelations(t *testing.T) {
	parent := NewState(1, 2, 1000, 1)
	other := NewState(2, 2, 1000, 1)
	child := NewState(3, 2, 1000, 1)
	if parent.MayHoldReadier() {
		t.Fatal("fresh task holds a readier relation")
	}
	child.SetReadier(parent)
	if !parent.MayHoldReadier() {
		t.Fatal("SetReadier did not count")
	}
	child.SetReadier(other)
	if parent.MayHoldReadier() || !other.MayHoldReadier() {
		t.Fatal("replacing the readier did not move the count")
	}
	child.SetExecutionActive(true)
	child.SetExecutionActive(false)
	if other.MayHoldReadier() {
		t.Fatal("the readied slice's handoff did not clear the count")
	}

	waiting := NewState(4, 2, 1000, 1)
	waiting.SetState(TaskSuspended)
	if !waiting.ResumeAtRow(1, types.NewInt(0), parent, 0, 1, time.Now()) {
		t.Fatal("resume() did not ready the suspended task")
	}
	if !parent.MayHoldReadier() {
		t.Fatal("resume() readying did not count")
	}
}
