package server

import (
	"sync"
	"testing"

	dbformat "github.com/MongooseMoo/barn/db/format"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/types"
)

func recordStoreChanges(store *dbstore.Store) (take func() []*dbstore.Change) {
	var mu sync.Mutex
	var changes []*dbstore.Change
	store.SetChangeRecorder(func(c *dbstore.Change) {
		mu.Lock()
		defer mu.Unlock()
		changes = append(changes, c)
	})
	return func() []*dbstore.Change {
		mu.Lock()
		defer mu.Unlock()
		taken := changes
		changes = nil
		return taken
	}
}

// The recorded connections are the ones a checkpoint would save.
func TestRecordsConnections(t *testing.T) {
	store := dbstore.NewStore()
	for id := types.ObjID(0); id < 4; id++ {
		addTestObject(t, store, id, dbstore.FlagUser|dbstore.FlagWizard)
	}
	runtime := engine.NewRuntime(store)
	t.Cleanup(runtime.Stop)
	p := NewInputProcessor(store, runtime)
	cm := NewConnectionManager(0)
	p.SetConnectionManager(cm)
	take := recordStoreChanges(store)
	open := make(map[int64]dbformat.ActiveConnection)
	check := func(step string) {
		t.Helper()
		for _, c := range take() {
			if conn := c.Connection; conn == nil {
				continue
			} else if conn.Closed {
				delete(open, conn.ID)
			} else {
				open[conn.ID] = dbformat.ActiveConnection{Player: conn.Player, Listener: conn.Listener}
			}
		}
		want := make(map[int64]dbformat.ActiveConnection)
		saved := cm.CheckpointConnections()
		for i, conn := range cm.connectionsByID() {
			want[conn.ID] = saved[i]
		}
		if len(open) != len(want) {
			t.Fatalf("%s: recorded %v, want %v", step, open, want)
		}
		for id, conn := range want {
			if open[id] != conn {
				t.Errorf("%s: connection %d recorded %v, want %v", step, id, open[id], conn)
			}
		}
	}

	first := cm.NewConnectionFromTransport(newRecordingTransport("first"))
	second := cm.NewConnectionFromTransport(newRecordingTransport("second"))
	check("connect")
	p.loginPlayer(first, 2, false)
	check("login")
	if err := cm.SwitchPlayer(2, 3); err != nil {
		t.Fatal(err)
	}
	check("switch_player")
	p.loginPlayer(second, 3, false)
	check("reconnect")
	cm.CloseConnections("")
	check("close")
	if len(open) != 0 {
		t.Errorf("still open: %v", open)
	}
}

// Values stay recorded as waiting until their :recycle verb has run.
func TestRecordsFinalizationQueue(t *testing.T) {
	store := dbstore.NewStore()
	addTestObject(t, store, 0, dbstore.FlagWizard)
	class := addTestObject(t, store, 1, dbstore.FlagWizard)
	addTestVerb(store, class, ":recycle", "#0.name = \"recycled\";")
	runtime := engine.NewRuntime(store)
	t.Cleanup(runtime.Stop)
	take := recordStoreChanges(store)
	runtime.HoldFinalizationUntilStarted()
	runtime.AdoptPendingFinalizations([]types.Value{types.NewWaif(class, 0)})
	queued := take()
	if len(queued) != 1 || queued[0].Finalization == nil || len(queued[0].Finalization.Waifs) != 1 {
		t.Fatalf("queueing a WAIF recorded %+v", queued)
	}
	runtime.ReleaseStartupFinalization()
	runtime.Stop()
	ran, settled := -1, -1
	for i, c := range take() {
		if len(c.Objects) != 0 {
			ran = i
		}
		if f := c.Finalization; f != nil && f.Settled && f.Batch == queued[0].Finalization.Batch {
			settled = i
		}
	}
	if ran < 0 || settled < ran {
		t.Errorf(":recycle wrote in change %d, batch settled in change %d", ran, settled)
	}
}
