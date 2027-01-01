package store

import (
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func indexedPlayerStore(tb testing.TB, size int) *Store {
	tb.Helper()
	s := NewStore()
	for n := range size {
		obj := NewObject(types.ObjID(n), 0)
		if n%256 == 0 {
			obj.flags = FlagUser
		}
		if err := s.Add(obj); err != nil {
			tb.Fatal(err)
		}
	}
	return s
}

func TestPlayerIndexEmpty(t *testing.T) {
	s := NewStore()
	if got := s.Players(); got == nil || len(got) != 0 {
		t.Fatalf("empty players = %#v", got)
	}
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	id, ec := tx.CreateObject(nil, 0)
	mustOK(t, ec)
	mustOK(t, tx.SetObjectFlag(id, FlagUser, true))
	if got := tx.Players(); !slices.Equal(got, []types.ObjID{id}) {
		t.Fatalf("first staged player = %v", got)
	}
	mustOK(t, tx.Commit())
	if got := s.Players(); !slices.Equal(got, []types.ObjID{id}) {
		t.Fatalf("first committed player = %v", got)
	}
}

func TestPlayerIndexPrivateMembership(t *testing.T) {
	s := indexedPlayerStore(t, 514)
	d := s.DirectTxn()
	base := d.PlayersList()
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	mustOK(t, tx.SetObjectName(1, "unrelated"))
	if tx.PlayersList() != base {
		t.Error("unrelated staged write rebuilt the player list")
	}
	mustOK(t, tx.SetObjectFlag(1, FlagUser, true))
	mustOK(t, tx.SetObjectFlag(256, FlagUser, false))
	created, ec := tx.CreateObject(nil, 0)
	mustOK(t, ec)
	mustOK(t, tx.SetObjectFlag(created, FlagUser, true))
	if handled, ec := tx.RecycleObject(512); !handled || ec != types.E_NONE {
		t.Fatalf("staged recycle = %t, %v", handled, ec)
	}
	want := []types.ObjID{0, 1, created}
	if got := tx.Players(); !slices.Equal(got, want) {
		t.Fatalf("staged players = %v, want %v", got, want)
	}
	if d.PlayersList() != base {
		t.Fatal("staged view replaced committed membership")
	}
	old := s.BeginSnapshot(0)
	defer old.Release()
	mustOK(t, tx.Commit())
	if got := d.Players(); !slices.Equal(got, want) {
		t.Fatalf("committed players = %v, want %v", got, want)
	}
	if got := old.Players(); !slices.Equal(got, []types.ObjID{0, 256, 512}) {
		t.Fatalf("historical players = %v", got)
	}
	mustOK(t, old.SetObjectName(3, "dependent"))
	if ec := old.Commit(); ec != types.E_INVARG || !old.ValidationFailed() {
		t.Fatalf("stale membership commit = %v, validation failed = %t", ec, old.ValidationFailed())
	}
}

func TestPlayerIndexRenumberRecycleAndAdoption(t *testing.T) {
	s := indexedPlayerStore(t, 514)
	before := s.BeginSnapshot(0)
	defer before.Release()
	if err := s.Renumber(256, 800); err != nil {
		t.Fatal(err)
	}
	if err := s.Recycle(512); err != nil {
		t.Fatal(err)
	}
	if got := s.Players(); !slices.Equal(got, []types.ObjID{0, 800}) {
		t.Fatalf("live players = %v", got)
	}
	if got := before.Players(); !slices.Equal(got, []types.ObjID{0, 256, 512}) {
		t.Fatalf("old players = %v", got)
	}
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	tx.ForgetObject(0)
	if got := tx.Players(); !slices.Equal(got, []types.ObjID{800}) {
		t.Fatalf("players after forget = %v", got)
	}
	mustOK(t, tx.AdoptLiveObject(0))
	if got := tx.Players(); !slices.Equal(got, []types.ObjID{0, 800}) {
		t.Fatalf("players after adopt = %v", got)
	}
}

// players() lists objects in the order they became players, as Toast does
// (db_objects.cc db_set_object_flag, db_renumber_object), in every view.
func TestPlayersInMembershipOrder(t *testing.T) {
	s := NewStore()
	for _, id := range []types.ObjID{0, 1, 2, 4, 5} {
		if err := s.Add(NewObject(id, 0)); err != nil {
			t.Fatal(err)
		}
	}
	check := func(tx *StoreTxn, want ...types.ObjID) {
		t.Helper()
		if got := tx.Players(); !slices.Equal(got, want) {
			t.Errorf("players = %v, want %v", got, want)
		}
	}
	direct := s.DirectTxn()
	mustOK(t, direct.SetObjectFlag(4, FlagUser, true))
	mustOK(t, direct.SetObjectFlag(2, FlagUser, true))
	check(direct, 4, 2)
	old := s.BeginSnapshot(0)
	defer old.Release()

	tx := s.BeginSnapshot(0)
	defer tx.Release()
	mustOK(t, tx.SetObjectFlag(5, FlagUser, true))
	mustOK(t, tx.SetObjectFlag(1, FlagUser, true))
	mustOK(t, tx.SetObjectFlag(2, FlagUser, true))
	check(tx, 4, 2, 5, 1)
	mustOK(t, tx.SetObjectFlag(4, FlagUser, false))
	mustOK(t, tx.SetObjectFlag(4, FlagUser, true))
	check(tx, 2, 5, 1, 4)
	mustOK(t, tx.Commit())
	check(direct, 2, 5, 1, 4)
	check(old, 4, 2)

	if err := s.Renumber(5, 3); err != nil {
		t.Fatal(err)
	}
	check(direct, 2, 3, 1, 4)
	if got := s.Snapshot().Players; !slices.Equal(got, []types.ObjID{2, 3, 1, 4}) {
		t.Errorf("saved players = %v", got)
	}
}

func TestPlayerIndexAtomicPublication(t *testing.T) {
	s := indexedPlayerStore(t, 2)
	first := s.DirectTxn().playerListView()
	done := make(chan struct{})
	ready := make(chan struct{})
	stop := make(chan struct{})
	go func() {
		defer close(done)
		close(ready)
		for {
			if got := s.Players(); len(got) != 1 || (got[0] != 0 && got[0] != 1) {
				t.Errorf("partial player publication: %v", got)
				return
			}
			select {
			case <-stop:
				return
			default:
			}
		}
	}()
	defer func() {
		close(stop)
		<-done
	}()
	<-ready
	for i := range 101 {
		tx := s.BeginSnapshot(0)
		mustOK(t, tx.SetObjectFlag(0, FlagUser, i%2 != 0))
		mustOK(t, tx.SetObjectFlag(1, FlagUser, i%2 == 0))
		ec := tx.Commit()
		tx.Release()
		mustOK(t, ec)
	}
	if got := s.Players(); !slices.Equal(got, []types.ObjID{1}) {
		t.Fatalf("last players = %v", got)
	}
	if len(first.players) != 1 || first.players[0].id != 0 {
		t.Fatalf("publication mutated cached players: %v", first.players)
	}
}

func BenchmarkPlayerIndex(b *testing.B) {
	s := indexedPlayerStore(b, 16384)
	b.Run("staged", func(b *testing.B) {
		tx := s.BeginSnapshot(0)
		defer tx.Release()
		if ec := tx.SetObjectFlag(1, FlagUser, true); ec != types.E_NONE {
			b.Fatal(ec)
		}
		b.ReportAllocs()
		for b.Loop() {
			if got := tx.PlayersList().Len(); got != 65 {
				b.Fatal(got)
			}
		}
	})
	b.Run("toggle-and-read", func(b *testing.B) {
		tx := s.DirectTxn()
		b.ReportAllocs()
		for b.Loop() {
			for _, flag := range []bool{true, false} {
				if ec := tx.SetObjectFlag(1, FlagUser, flag); ec != types.E_NONE {
					b.Fatal(ec)
				}
				tx.PlayersList()
			}
		}
	})
}
