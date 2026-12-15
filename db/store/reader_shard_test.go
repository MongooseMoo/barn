package store

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func taskOptionStore(t testing.TB) *Store {
	t.Helper()
	s := NewStore()
	for id := types.ObjID(0); id <= 2; id++ {
		if err := s.Add(NewObject(id, 0)); err != nil {
			t.Fatal(err)
		}
		key, value := "fg_ticks", types.NewInt(int64(id)*1000)
		if id == 0 {
			key, value = "server_options", types.NewObj(1)
		}
		if ec := s.DirectTxn().DefineProperty(id, key, NewProperty(value, 0, PropRead|PropWrite, false, true)); ec != types.E_NONE {
			t.Fatal(ec)
		}
	}
	return s
}

func TestDirectTaskOption(t *testing.T) {
	s := taskOptionStore(t)
	tx := s.DirectTxn()
	old := s.BeginSnapshot(0)
	defer old.Release()
	if tx.TaskOption("fg_ticks").Int() != 1000 {
		t.Fatal("initial ticks")
	}
	if ec := tx.SetPropertyValue(1, "fg_ticks", types.NewInt(1200)); ec != types.E_NONE || tx.TaskOption("fg_ticks").Int() != 1200 {
		t.Fatal("stale option")
	}
	if ec := tx.SetPropertyValue(0, "server_options", types.NewObj(2)); ec != types.E_NONE || tx.TaskOption("fg_ticks").Int() != 2000 {
		t.Fatal("stale root")
	}
	if got := old.TaskOption("fg_ticks").Int(); got != 1000 {
		t.Fatalf("snapshot ticks = %d", got)
	}
	if got := tx.TaskOption("bg_ticks"); got.Type() != types.TYPE_NONE {
		t.Fatalf("absent option = %v", got)
	}
}

func BenchmarkDirectTaskOption(b *testing.B) {
	tx := taskOptionStore(b).DirectTxn()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if tx.TaskOption("fg_ticks").Int() != 1000 {
				b.Error("incorrect foreground budget")
				return
			}
		}
	})
}
