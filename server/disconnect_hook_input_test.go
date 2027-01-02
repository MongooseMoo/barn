package server

import (
	"testing"
	"time"

	"github.com/MongooseMoo/barn/command"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// ToastStunt calls the disconnect hook before it marks the input queue as not
// connected (server.cc main_loop and server_close, tasks.cc free_task_queue).
// The hook sees it as connected until its first slice ends; no other task does
// (conformance server/disconnect_hook_input.yaml).
func TestDisconnectHookSeesItsInputConnected(t *testing.T) {
	_, processor := newOfflineUsageServer(t)
	store := processor.store
	if code := store.DirectTxn().DefineProperty(0, "got", dbstore.NewProperty(types.NewList(nil), 0, dbstore.PropRead|dbstore.PropWrite, false, true)); code != types.E_NONE {
		t.Fatal(code)
	}
	addTestVerb(store, 0, "user_client_disconnected",
		"q = queue_info(args[1]);",
		`got = {q["connected"], args[1] in queue_info(), read(args[1], 1)};`,
		"got = {@got, read(args[1])};", // the verb has no debug flag, so errors are values
		"#0.got = {@got, read(args[1], 1), queue_info(args[1])};")

	cm := processor.connManager
	conn := cm.NewConnectionFromTransport(newRecordingTransport("client"))
	conn.SetPlayer(4)
	cm.mu.Lock()
	delete(cm.playerConns, types.ObjID(-conn.ID))
	cm.playerConns[4] = conn
	cm.mu.Unlock()
	processor.processDisconnect(command.InputEvent{ConnID: conn.ID, IsDisconnect: true})

	const want = "{true, 1, 0, E_INVARG, E_INVARG, 0}"
	got := ""
	for deadline := time.Now().Add(5 * time.Second); got != want && time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		value, _ := store.DirectTxn().PropertyValue(0, "got")
		got = value.String()
	}
	if got != want {
		t.Errorf("the hook got %s, want %s", got, want)
	}
	if info, ok := processor.OfflineInputInfo(4, 0); ok {
		t.Errorf("the queue %+v outlasts the hook", info)
	}
}
