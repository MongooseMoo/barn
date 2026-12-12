package server

import (
	"io"
	"log/slog"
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

// BenchmarkConnectionCommandInput complements the inexpensive pre-login
// benchmark with a logged-in command that executes a real VM slice.
func BenchmarkConnectionCommandInput(b *testing.B) {
	const connections = 32
	logger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	b.Cleanup(func() { slog.SetDefault(logger) })
	store := dbstore.NewStore()
	system := dbstore.NewObjectBuilder(0)
	system.SetOwner(0)
	system.SetFlags(dbstore.FlagWizard)
	if err := store.Add(system.Build()); err != nil {
		b.Fatal(err)
	}
	manager := NewConnectionManager(0)
	var ids [connections]int64
	for i := range ids {
		player := types.ObjID(i + 1)
		builder := dbstore.NewObjectBuilder(player)
		builder.SetOwner(player)
		builder.SetFlags(dbstore.FlagUser | dbstore.FlagProgrammer)
		if err := store.Add(builder.Build()); err != nil {
			b.Fatal(err)
		}
		conn := manager.NewConnectionFromTransport(stubTransport{})
		b.Cleanup(func() { _ = conn.Close() })
		if err := manager.SwitchPlayer(types.ObjID(-conn.ID), player); err != nil {
			b.Fatal(err)
		}
		ids[i] = conn.ID
	}
	runtime := engine.NewRuntime(store)
	b.Cleanup(runtime.Stop)
	processor := NewInputProcessor(store, runtime)
	processor.SetConnectionManager(manager)
	processor.Start()
	b.Cleanup(processor.Stop)
	// Verify a VM expression ran through the normal input worker before timing.
	first := manager.getConnectionByConnID(ids[0])
	before := first.LastInputTaskID()
	done := make(chan struct{})
	processor.EnqueueInput(command.InputEvent{ConnID: first.ID, Player: 1, Line: "eval return 7;", Done: done})
	<-done
	if first.LastInputTaskID() == before {
		b.Fatal("eval did not execute a task")
	}
	var sequence atomic.Uint64
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		index := (sequence.Add(1) - 1) % connections
		complete := make(chan struct{}, 1)
		input := command.InputEvent{ConnID: ids[index], Player: types.ObjID(index + 1), Line: "eval return 7;", OnProcessed: func() {
			complete <- struct{}{}
		}}
		for pb.Next() {
			processor.EnqueueInput(input)
			<-complete
		}
	})
}
