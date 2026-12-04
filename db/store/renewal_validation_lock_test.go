package store

import (
	"testing"
	"time"

	"github.com/MongooseMoo/barn/types"
)

func TestRenewalValidationSharesReadersAndExcludesPublishers(t *testing.T) {
	s := oneBodyStore(t)
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	if _, ec := tx.ObjectName(0); ec != types.E_NONE {
		t.Fatal(ec)
	}

	startValidation := func() (<-chan struct{}, <-chan types.ErrorCode) {
		started, done := make(chan struct{}), make(chan types.ErrorCode, 1)
		go func() {
			close(started)
			done <- tx.validateReads()
		}()
		return started, done
	}

	s.mu.RLock()
	_, done := startValidation()
	select {
	case ec := <-done:
		s.mu.RUnlock()
		if ec != types.E_NONE {
			t.Fatal(ec)
		}
	case <-time.After(time.Second):
		s.mu.RUnlock()
		<-done
		t.Fatal("renewal validation waited for an unrelated shared reader")
	}

	s.commitMu.Lock()
	started, done := startValidation()
	<-started
	select {
	case <-done:
		s.commitMu.Unlock()
		t.Fatal("renewal validation bypassed the publication mutex")
	case <-time.After(20 * time.Millisecond):
		s.commitMu.Unlock()
	}
	select {
	case ec := <-done:
		if ec != types.E_NONE {
			t.Fatal(ec)
		}
	case <-time.After(time.Second):
		t.Fatal("validation did not complete after publication unlocked")
	}
}

func TestBoundaryRenewalReportsObjectAndTaskRowConflictsInOrder(t *testing.T) {
	s := oneBodyStore(t)
	before := s.PutTaskRow(7, TaskRow{Owner: 0, Status: TaskRowSuspended})
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	if _, ec := tx.ObjectName(0); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if _, found := tx.ReadTaskRow(7); !found {
		t.Fatal("task row missing")
	}
	if ec := s.DirectTxn().SetObjectName(0, "changed"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	after := s.PutTaskRow(7, TaskRow{Owner: 0, Status: TaskRowQueued})

	next, published, ec := tx.CommitAndRenewCarryingReads()
	if next != tx || published || ec != types.E_INVARG || !tx.ValidationFailed() {
		t.Fatalf("boundary returned same=%v published=%v code=%v conflict=%v", next == tx, published, ec, tx.ValidationFailed())
	}
	conflicts := tx.meta.conflicts
	if len(conflicts) != 2 || conflicts[0].Kind != ConflictScalar || conflicts[1].Kind != ConflictTask ||
		conflicts[1].Name != "7" || conflicts[1].Read != before || conflicts[1].Live != after {
		t.Errorf("validation conflicts = %+v; want scalar followed by task row 7 version %d → %d", conflicts, before, after)
	}
}
