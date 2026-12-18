package engine

import (
	"sync"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// Each connection executes real MOO commands, with the read far enough
// ahead of the write for concurrent room updates to conflict. Assert every
// increment survived, independent of timings and retry counts.
func TestRoomCommandsKeepEveryUpdate(t *testing.T) {
	const players, commands = 4, 40
	for _, sameRoom := range []bool{true, false} {
		store, rooms, shared := buildWriteStore(t, players)
		for i := range players {
			player := types.ObjID(20 + i)
			addServerVerbTestObject(t, store, player, dbstore.FlagUser)
			if sameRoom {
				rooms[i] = shared
			}
			if ec := store.DirectTxn().MoveObject(player, rooms[i], 0); ec != types.E_NONE {
				t.Fatal(ec)
			}
		}
		_, ec := store.AddVerb(3, dbstore.NewVerb([]string{"do_command"}, 3,
			dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
			dbstore.VerbArgs{This: "none", Prep: "none", That: "none"},
			[]string{"r = player.location; c = r.counter; x = 0; for i in [1..500]; x = x + i; endfor; r.counter = c + 1; return x;"}))
		if ec != types.E_NONE {
			t.Fatal(ec)
		}
		rt := newRuntimeWithWorkerCount(store, config.Options{}, players)
		var wg sync.WaitGroup
		start := time.Now()
		for i := range players {
			wg.Go(func() {
				w := rt.NewCommandWorker()
				defer w.Close()
				for range commands {
					result, err := w.RunDoCommand(3, nil, types.ObjID(20+i), "count", nil)
					if err != nil || result.Val != types.NewInt(125250) {
						t.Errorf("command failed: %+v, %v", result, err)
						return
					}
				}
			})
		}
		wg.Wait()
		elapsed := time.Since(start)
		rt.Stop()
		want := int64(commands)
		if sameRoom {
			want *= players
		}
		for _, room := range rooms {
			if v, ec := store.DirectTxn().PropertyValue(room, "counter"); ec != types.E_NONE || v != types.NewInt(want) {
				t.Fatalf("room %d got %v (%v), want %d", room, v, ec, want)
			}
		}
		t.Logf("sameRoom=%v commands=%d conflicts=%d time=%v", sameRoom, players*commands, store.CommitConflicts(), elapsed)
	}
}

func BenchmarkPoolDispatch(b *testing.B) {
	s := newWorkerScheduler(1, func(*Task) bool { return true }, func(t *Task, cpu *task.CPUWorker) error {
		t.SetCPUWorker(cpu)
		defer t.SetCPUWorker(nil)
		if !t.BeginCPUExecution() {
			b.Error("could not start task clock")
		}
		t.EndCPUExecution()
		return nil
	})
	defer s.Stop()
	now := time.Now()
	item := testTask(1, now)
	done := make(chan struct{}, 1)
	complete := func(schedulerResult) { done <- struct{}{} }
	b.ReportAllocs()
	for b.Loop() {
		s.Enqueue(item)
		if n := s.Dispatch(now, nil, func(*Task) bool { return true }, complete); n != 1 {
			b.Fatalf("started %d", n)
		}
		<-done
	}
}
