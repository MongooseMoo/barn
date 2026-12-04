package store

import (
	"slices"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/types"
)

func TestDirectPlayersDoesNotWaitForPublicationLock(t *testing.T) {
	s := NewStore()
	for _, id := range []types.ObjID{9, 3, 7} {
		builder := NewObjectBuilder(id)
		if id != 7 {
			builder.SetFlags(FlagUser)
		}
		if err := s.Add(builder.Build()); err != nil {
			t.Fatal(err)
		}
	}

	s.commitMu.Lock()
	defer s.commitMu.Unlock()
	found := make(chan []types.ObjID, 1)
	go func() { found <- s.Players() }()
	select {
	case ids := <-found:
		if want := []types.ObjID{3, 9}; !slices.Equal(ids, want) {
			t.Fatalf("Players() = %v, want %v", ids, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Players waited for the commit publication lock")
	}
}

func BenchmarkDirectPlayersConcurrentCommit(b *testing.B) {
	s := NewStore()
	for id := types.ObjID(0); id < 8192; id++ {
		builder := NewObjectBuilder(id)
		if id%128 == 0 {
			builder.SetFlags(FlagUser)
		}
		if err := s.Add(builder.Build()); err != nil {
			b.Fatal(err)
		}
	}

	stop := make(chan struct{})
	ready := make(chan struct{})
	done := make(chan int, 1)
	go func() {
		count := 0
		for {
			if ids := s.Players(); len(ids) != 64 {
				b.Errorf("Players returned %d IDs, want 64", len(ids))
			}
			count++
			if count == 1 {
				close(ready)
			}
			select {
			case <-stop:
				done <- count
				return
			default:
			}
		}
	}()
	defer func() {
		close(stop)
		b.ReportMetric(float64(<-done)/float64(b.N), "scans/op")
	}()
	<-ready
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tx := s.BeginSnapshot(0)
		err := tx.SetObjectFlag(1, FlagWizard, i%2 == 0)
		if err == types.E_NONE {
			err = tx.Commit()
		}
		tx.Release()
		if err != types.E_NONE {
			b.Fatal(err)
		}
	}
	b.StopTimer()
}
