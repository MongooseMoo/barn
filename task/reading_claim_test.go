package task

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestResumeReadingAndClaimUsesCurrentReader(t *testing.T) {
	const first, second types.ObjID = 7, 8
	reader := NewState(1, first, 100, 1)
	reader.SetReadingPlayer(first)
	reader.SuspendIndefinite()
	reader.SetReadingPlayer(second)

	if reader.ResumeReadingAndClaim(first, types.NewStr("old input")) {
		t.Fatal("claimed a read for the previous player")
	}
	if !reader.IsReadingFrom(second) {
		t.Fatal("rejected input changed the suspended read")
	}
	if !reader.ResumeReadingAndClaim(second, types.NewStr("current input")) {
		t.Fatal("current reader could not claim the task")
	}
	if reader.GetState() != TaskRunning || reader.WakeValue.Str() != "current input" {
		t.Fatal("reader was not claimed with the current input")
	}
	if reader.ResumeReadingAndClaim(second, types.NewStr("duplicate input")) {
		t.Fatal("claimed a task that was already running")
	}
}
