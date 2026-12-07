package server

import (
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/command"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/types"
)

func TestListenerTimeoutAndRecycleMessages(t *testing.T) {
	custom := types.NewList([]types.Value{types.NewStr("first"), types.NewInt(2), types.NewStr("last")})
	for _, test := range []struct {
		name          string
		recycle       bool
		printMessages bool
		message       types.Value
		want          []string
	}{
		{name: "timeout default", printMessages: true, message: types.None, want: []string{"notified", "*** Timed-out waiting for login. ***"}},
		{name: "timeout custom", printMessages: true, message: custom, want: []string{"notified", "first", "last"}},
		{name: "timeout quiet", message: custom, want: []string{"notified"}},
		{name: "recycle default", recycle: true, printMessages: true, message: types.None, want: []string{"queued", "*** Recycled ***"}},
		{name: "recycle custom", recycle: true, printMessages: true, message: custom, want: []string{"queued", "first", "last"}},
		{name: "recycle quiet", recycle: true, message: custom, want: []string{"queued"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := dbstore.NewStore()
			addTestObject(t, store, 2, dbstore.FlagWizard)
			listener := addTestObject(t, store, 10, 0)
			addTestVerb(store, listener, "user_disconnected", `notify(player, "notified");`)
			if !test.message.IsNone() {
				option := "timeout_msg"
				if test.recycle {
					option = "recycle_msg"
				}
				tx := store.DirectTxn()
				for name, value := range map[string]types.Value{"server_options": types.NewObj(listener), option: test.message} {
					if code := tx.DefineProperty(listener, name, dbstore.NewProperty(value, 2, dbstore.PropRead, false, true)); code != types.E_NONE {
						t.Fatalf("define %s: %v", name, code)
					}
				}
			}

			rt := engine.NewRuntime(store)
			defer rt.Stop()
			processor := NewInputProcessor(store, rt)
			cm := NewConnectionManager(7777)
			processor.SetConnectionManager(cm)
			session := rt.Session()
			host := session.Host()
			host.ConnManager = cm
			session.ConfigureHost(host)
			transport := newRecordingTransport("client")
			conn := cm.NewConnectionFromTransport(transport)
			defer conn.Close()
			conn.SetListener(listener, 7777, test.printMessages)
			player := types.ObjID(-conn.ID)

			if test.recycle {
				const recycledPlayer = 2
				if err := cm.SwitchPlayer(player, recycledPlayer); err != nil {
					t.Fatal(err)
				}
				conn.Buffer("queued")
				if err := cm.RecyclePlayer(recycledPlayer); err != nil {
					t.Fatal(err)
				}
				if !transport.isClosed() {
					t.Fatal("recycled player's transport is still open")
				}
			} else {
				processor.processLoginTimeout(command.InputEvent{ConnID: conn.ID, Player: player, IsTimeout: true})
			}
			if got := transport.writtenLines(); !slices.Equal(got, test.want) {
				t.Fatalf("output = %q, want %q", got, test.want)
			}
			if hook := conn.getDisconnectHook(); hook != "" {
				t.Fatalf("hook on subsequent cleanup = %q, want none", hook)
			}
		})
	}
}
