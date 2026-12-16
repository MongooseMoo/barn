package store

import (
	"testing"
	"time"

	"github.com/MongooseMoo/barn/types"
)

func TestQuickLocationDoesNotWaitForWriter(t *testing.T) {
	s, ids := immutFixture(t, 2)
	if ec := s.DirectTxn().MoveObject(ids[0], ids[1], 0); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if got := s.QuickLocation(ids[0]); got != ids[1] {
		t.Fatalf("location = %d, want %d", got, ids[1])
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	hint := make(chan types.ObjID, 1)
	go func() { hint <- s.QuickLocation(ids[0]) }()
	select {
	case got := <-hint:
		if got != types.ObjNothing {
			t.Fatalf("busy hint = %d", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("scheduler hint waited on a store writer")
	}
}
