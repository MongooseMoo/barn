package task

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func BenchmarkActivationPublication(b *testing.B) {
	state := NewState(1, 0, 1000, 1)
	frame := types.ActivationFrame{This: 1, Programmer: 2, Verb: "nested", VerbLoc: 1}
	state.PushFrame(types.ActivationFrame{This: 0, Verb: "root"})
	state.PushFrame(frame)
	state.PopFrame()
	b.ReportAllocs()
	for b.Loop() {
		state.PushFrame(frame)
		state.PopFrame()
	}
}

func TestConcurrentActivationPublicationsRemainCoherent(t *testing.T) {
	state := NewState(1, 0, 1000, 1)
	root := types.ActivationFrame{This: 1, Programmer: 2, Verb: "root"}
	state.PushFrame(root)
	state.SetState(TaskRunning)
	start, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		<-start
		for range 5000 {
			state.PushFrame(types.ActivationFrame{This: 9, Programmer: 3, Verb: "nested"})
			state.PopFrame()
		}
	}()
	defer func() { <-done }()
	close(start)
	for range 5000 {
		frames := state.GetCallStack()
		if len(frames) == 0 || len(frames) > 2 || frames[0].This != root.This || frames[0].Verb != root.Verb {
			t.Fatalf("concurrent stack has invalid root: %+v", frames)
		}
		if len(frames) == 2 && (frames[1].This != 9 || frames[1].Programmer != 3 || frames[1].Verb != "nested") {
			t.Fatalf("concurrent nested activation is incomplete: %+v", frames[1])
		}
	}
}
