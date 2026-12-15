package store

import (
	"fmt"
	"runtime"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/types"
)

func TestHistoryPublicationReleasesCommitLock(t *testing.T) {
	s := NewStore()
	if err := s.Add(NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	reader := s.BeginSnapshot(0)
	defer reader.Release()
	for i := 1; i < historyReaderPruneMin; i++ {
		if ec := s.DirectTxn().SetObjectName(0, fmt.Sprint(i)); ec != types.E_NONE {
			t.Fatal(ec)
		}
	}
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	if ec := tx.SetObjectName(0, "new"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	// Stop the census after the publication clock has advanced.
	s.readers.floorMu.Lock()
	done := make(chan types.ErrorCode, 1)
	go func() { done <- tx.Commit() }()
	until := time.Now().Add(2 * time.Second)
	free := false
	for time.Now().Before(until) {
		if s.clock.Load() > tx.readTS && s.commitMu.TryLock() {
			s.commitMu.Unlock()
			free = true
			break
		}
		runtime.Gosched()
	}
	s.readers.floorMu.Unlock()
	if ec := <-done; ec != types.E_NONE || !free {
		t.Fatalf("commit=%v, commit mutex free during pruning=%t", ec, free)
	}
	if name, ec := reader.ObjectName(0); ec != types.E_NONE || name == "new" {
		t.Fatalf("old snapshot saw %q (%v)", name, ec)
	}
}
