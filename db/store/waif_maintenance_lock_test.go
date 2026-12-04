package store

import (
	"testing"
	"time"

	"github.com/MongooseMoo/barn/types"
)

func TestWaifMaintenanceDoesNotWaitForObjectStoreLock(t *testing.T) {
	s := NewStore()
	value := types.NewWaif(1, 0)
	s.RegisterWaif(1, value)
	direct := s.DirectTxn()
	write := func(n int64) {
		t.Helper()
		if ec := direct.SetWaifProperty(value, "state", types.NewInt(n)); ec != types.E_NONE {
			t.Fatal(ec)
		}
	}
	write(1)
	oldest := s.BeginSnapshot(0)
	defer oldest.Release()
	write(2)
	middle := s.BeginSnapshot(0)
	defer middle.Release()
	write(3)
	if due := s.waifs.due.Load(); due == 0 {
		t.Fatal("fixture did not retain WAIF history")
	}

	s.mu.Lock()
	done := make(chan struct{})
	go func() {
		temporary := types.NewWaif(2, 0)
		s.RegisterWaif(2, temporary)
		s.unregisterWaif(2, temporary.WaifIdentity())
		oldest.Release()
		close(done)
	}()
	select {
	case <-done:
		s.mu.Unlock()
	case <-time.After(2 * time.Second):
		s.mu.Unlock()
		<-done
		t.Fatal("WAIF registry or due-history pruning waited on the object store")
	}

	got, found, ec := middle.WaifProperty(value, "state")
	if !found || ec != types.E_NONE || got.Int() != 2 {
		t.Errorf("first read of retained snapshot = %v, %v, %v; want 2", got, found, ec)
	}
	if got := s.WaifCountByClass(); len(got) != 1 || got[1] != 1 {
		t.Errorf("WAIF class counts = %v; want one value in class 1", got)
	}
	middle.Release()
	if s.waifs.pending.Load() || s.waifs.due.Load() != 0 {
		t.Error("WAIF history remained due after both snapshot releases")
	}
}
