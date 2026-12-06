package server

import (
	"sync/atomic"
	"testing"

	"github.com/MongooseMoo/barn/command"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/types"
)

func TestConnectionCountMatchesLivePlayerList(t *testing.T) {
	manager := NewConnectionManager(7777)
	first := manager.NewConnectionFromTransport(newRecordingTransport("first"))
	second := manager.NewConnectionFromTransport(newRecordingTransport("second"))
	t.Cleanup(func() { _ = first.Close() })
	t.Cleanup(func() { _ = second.Close() })
	if err := manager.SwitchPlayer(types.ObjID(-first.ID), 42); err != nil {
		t.Fatal(err)
	}

	checkCount := func(want int64) {
		t.Helper()
		if count, listed := manager.ConnectionCount(), len(manager.ConnectedPlayers(true)); count != want || int64(listed) != want {
			t.Fatalf("connection count = %d, player list = %d, want %d", count, listed, want)
		}
	}
	checkCount(2)
	if open, players := manager.connectionCounts(); open != 2 || players != 1 {
		t.Fatalf("operator connections = %d, players = %d; want 2 and 1", open, players)
	}
	// The disconnect event has not removed this map entry yet.
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	checkCount(1)
	if open, players := manager.connectionCounts(); open != 1 || players != 1 {
		t.Fatalf("closed pre-login connection: open = %d, players = %d; want 1 and 1", open, players)
	}
}

func BenchmarkConnectionContention(b *testing.B) {
	const connections = 256
	manager := NewConnectionManager(7777)
	ids := make([]int64, connections)
	for index := range ids {
		ids[index] = manager.NewConnectionFromTransport(newRecordingTransport("client")).ID
	}

	b.Run("Lookup", func(b *testing.B) {
		var sequence atomic.Uint64
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			index := sequence.Add(1)
			for pb.Next() {
				player := types.ObjID(-ids[index%connections])
				if manager.GetConnection(player) == nil {
					b.Error("missing active connection")
				}
				index++
			}
		})
	})
	b.Run("Gauge", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if count := manager.ConnectionCount(); count != connections {
				b.Errorf("active connections = %d", count)
			}
		}
	})
	b.Run("Input", func(b *testing.B) {
		store := dbstore.NewStore()
		runtime := engine.NewRuntime(store)
		defer runtime.Stop()
		processor := NewInputProcessor(store, runtime)
		processor.SetConnectionManager(manager)
		processor.Start()
		defer processor.Stop()

		var sequence atomic.Uint64
		b.ReportAllocs()
		b.ResetTimer()
		b.RunParallel(func(pb *testing.PB) {
			id := ids[sequence.Add(1)%connections]
			complete := make(chan struct{}, 1)
			input := command.InputEvent{ConnID: id, Player: types.ObjID(-id), Line: "status", OnProcessed: func() {
				complete <- struct{}{}
			}}
			for pb.Next() {
				processor.EnqueueInput(input)
				<-complete
			}
		})
	})
}
