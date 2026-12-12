package server

import (
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/command"
)

func TestInputLaneCompactsAndRefillsInOrder(t *testing.T) {
	lane := &inputLane{events: make([]command.InputEvent, 0, 4)}
	for _, event := range []command.InputEvent{
		{ConnID: 1, Line: "first", Done: make(chan struct{})},
		{ConnID: 1, Line: "second"},
		{ConnID: 1, Line: "timeout", IsTimeout: true},
		{ConnID: 1, Line: "pending"},
	} {
		lane.enqueue(event)
	}
	if first, second := lane.pop(), lane.pop(); first.Line != "first" || second.Line != "second" {
		t.Fatalf("dequeued %q and %q, want first and second", first.Line, second.Line)
	}
	if lane.events[0].Done != nil {
		t.Fatal("consumed queue slot still retains its completion receipt")
	}
	lane.enqueue(command.InputEvent{ConnID: 1, Line: "forced", AtFront: true})
	var got []string
	for len(lane.pending()) != 0 {
		got = append(got, lane.pop().Line)
	}
	if want := []string{"timeout", "forced", "pending"}; !slices.Equal(got, want) {
		t.Fatalf("dequeue order = %q, want %q", got, want)
	}
	if lane.head != 0 || cap(lane.events) != 4 {
		t.Fatalf("drained lane head = %d capacity = %d, want 0 and 4", lane.head, cap(lane.events))
	}
	lane.enqueue(command.InputEvent{ConnID: 1, Line: "refilled"})
	if got := lane.pop().Line; got != "refilled" || cap(lane.events) != 4 {
		t.Fatalf("refilled lane dequeued %q with capacity %d", got, cap(lane.events))
	}
	for range 2*maxPendingTransportInputs + 1 {
		lane.enqueue(command.InputEvent{ConnID: 1, Line: "burst"})
	}
	lane.keepPending(0)
	if lane.events != nil {
		t.Fatal("drained forced-input burst retained its oversized queue")
	}
}

func BenchmarkInputLane(b *testing.B) {
	for _, tc := range []struct {
		name  string
		depth int
	}{{"DrainRefill", 0}, {"Pipelined16", 16}} {
		b.Run(tc.name, func(b *testing.B) {
			lane := &inputLane{}
			input := command.InputEvent{ConnID: 1, Line: "look"}
			for range tc.depth {
				lane.enqueue(input)
			}
			b.ReportAllocs()
			for b.Loop() {
				lane.enqueue(input)
				if got := lane.pop(); got.Line != input.Line {
					b.Fatalf("dequeued %q, want %q", got.Line, input.Line)
				}
			}
		})
	}
}
