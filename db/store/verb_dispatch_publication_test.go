//go:build elle

package store

import (
	"testing"

	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/types"
)

func TestVerbDispatchAfterPublicationClockSwap(t *testing.T) {
	s := testChainStore(t)
	for _, name := range []string{"first", "target", "other"} {
		addVerbT(t, s, 0, []string{name}, VerbRead|VerbExecute)
	}
	warm := s.BeginSnapshot(0)
	want, definer, err := warm.findVerb(2, "target", true)
	warm.Release()
	if err != nil || want == nil || definer != 0 {
		t.Fatalf("warm dispatch = (%v, #%d, %v)", want, definer, err)
	}
	check := s.BeginSnapshot(0)
	got, _, err := check.findVerb(2, "target", true)
	usedMemo := check.usedVerbMemo
	check.Release()
	if err != nil || got != want || !usedMemo {
		t.Fatalf("prepublication dispatch = (%v, %v), memo used = %v", got, err, usedMemo)
	}

	writer := s.BeginSnapshot(0)
	defer writer.Release()
	first, ec := writer.ResolveVerbByIndex(0, 0)
	if ec != types.E_NONE {
		t.Fatalf("resolve first verb: %v", ec)
	}
	if ec := writer.DeleteResolvedVerb(first); ec != types.E_NONE {
		t.Fatalf("stage deletion: %v", ec)
	}

	reached := false
	isolationprobe.SetPause(func(point string, _ []string) {
		if point != "commit/verb-shape-visible" {
			return
		}
		reached = true
		// A shared-lock publication admits snapshots at this point. No other
		// goroutine is contending for the store lock in this test.
		reader := s.BeginSnapshot(0)
		defer reader.Release()
		if reader.readTS != writer.readTS+1 {
			t.Errorf("snapshot timestamp = %d, want %d", reader.readTS, writer.readTS+1)
		}
		verb, definer, err := reader.findVerb(2, "target", true)
		if err != nil || verb == nil || definer != 0 {
			t.Errorf("published dispatch = (%v, #%d, %v)", verb, definer, err)
		} else if verb.id != want.id {
			t.Errorf("published dispatch selected %q, want %q (memo used = %v)", verb.names, want.names, reader.usedVerbMemo)
		}
	})
	defer isolationprobe.SetPause(nil)
	if ec := writer.Commit(); ec != types.E_NONE {
		t.Fatalf("publish deletion: %v", ec)
	}
	if !reached {
		t.Fatal("shared verb publication did not reach the clock-swap pause")
	}
	if got := s.clock.Load(); got != writer.readTS+1 {
		t.Errorf("clock after commit = %d, want %d", got, writer.readTS+1)
	}
}
