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

func TestPlayersSharesOnlyCommittedMembership(t *testing.T) {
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
	direct := s.DirectTxn()
	base := direct.PlayersList()
	if got := base.Elements(); !slices.Equal(got, []types.Value{types.NewObj(3), types.NewObj(9)}) {
		t.Fatalf("loaded players = %v", got)
	}
	ids := direct.Players()
	ids[0] = 100
	if got := direct.Players(); !slices.Equal(got, []types.ObjID{3, 9}) {
		t.Fatalf("Go caller changed shared players: %v", got)
	}

	old := s.BeginSnapshot(0)
	defer old.Release()
	if got := old.PlayersList(); got != base || !old.readPlayers {
		t.Fatalf("old snapshot did not reuse the committed list and mark the read")
	}
	writer := s.BeginSnapshot(0)
	defer writer.Release()
	if ec := writer.SetObjectFlag(7, FlagUser, true); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if got := writer.Players(); !slices.Equal(got, []types.ObjID{3, 7, 9}) {
		t.Fatalf("staged promoted player missing: %v", got)
	}
	if got := direct.PlayersList(); got != base {
		t.Fatal("staged player replaced the committed list")
	}
	if ec := writer.Commit(); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if got := direct.Players(); !slices.Equal(got, []types.ObjID{3, 7, 9}) {
		t.Fatalf("fresh committed players = %v", got)
	}
	if got := old.Players(); !slices.Equal(got, []types.ObjID{3, 9}) {
		t.Fatalf("historical players = %v", got)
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
