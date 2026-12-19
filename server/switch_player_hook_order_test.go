package server

import (
	"sync"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/command"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/types"
)

// bannerReplyTransport delivers a client line the moment the connect banner is
// written, as a client does that waits for "*** Connected ***" before it speaks.
type bannerReplyTransport struct {
	*recordingTransport
	once  sync.Once
	reply func()
}

func (t *bannerReplyTransport) WriteOutput(line string, newline bool) error {
	err := t.recordingTransport.WriteOutput(line, newline)
	if line == "*** Connected ***" {
		t.once.Do(t.reply)
	}
	return err
}

// Toast's switch_player() only marks the connection switched; the main loop
// calls user_connected right after the slice (server.cc shandle pass), before
// it reads the connection's next line. A line the client sends after it sees
// the connect banner must therefore run after the hook.
func TestSwitchPlayerHookRunsBeforeLineSentAfterBanner(t *testing.T) {
	runSwitchPlayerHookOrder(t, "switch_player(player, #2);", "return 0;")
}

// ToastCore's do_login_command can suspend in connection_name_lookup() before
// it calls switch_player(), so the switch is published by a resumed slice
// while the connection's input lane is idle.
func TestResumedSwitchPlayerHookRunsBeforeLineSentAfterBanner(t *testing.T) {
	runSwitchPlayerHookOrder(t, "suspend(0);", "switch_player(player, #2);", "return 0;")
}

func runSwitchPlayerHookOrder(t *testing.T, login ...string) {
	t.Helper()
	store := dbstore.NewStore()
	system := addTestObject(t, store, 0, dbstore.FlagWizard)
	store.DirectTxn().DefineProperty(system, "events", dbstore.NewProperty(types.NewList(nil), 2, dbstore.PropRead|dbstore.PropWrite, false, true))
	player := addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard|dbstore.FlagProgrammer)
	listener := addTestObject(t, store, 10, dbstore.FlagWizard)
	addTestVerb(store, listener, "do_login_command", login...)
	addTestVerb(store, listener, "user_connected", `#0.events = {@#0.events, "user_connected"};`)
	store.AddVerb(player, dbstore.NewVerb([]string{"probe"}, 2,
		dbstore.VerbRead|dbstore.VerbExecute,
		dbstore.VerbArgs{This: "none", Prep: "none", That: "none"},
		[]string{`#0.events = {@#0.events, "probe"};`}))

	rt := engine.NewRuntime(store)
	t.Cleanup(rt.Stop)
	processor := NewInputProcessor(store, rt)
	cm := NewConnectionManager(7777)
	processor.SetConnectionManager(cm)
	setTestConnectionManager(rt.Session(), cm)
	processor.Start()
	t.Cleanup(processor.Stop)

	transport := &bannerReplyTransport{recordingTransport: newRecordingTransport("client")}
	conn := cm.NewConnectionFromTransport(transport)
	t.Cleanup(func() { _ = conn.Close() })
	conn.SetListener(10, 7789, true)
	transport.reply = func() {
		processor.EnqueueInput(command.InputEvent{ConnID: conn.ID, Player: player, Line: "probe"})
	}

	processor.EnqueueInput(command.InputEvent{ConnID: conn.ID, Player: types.ObjID(-conn.ID), Line: "connect"})

	deadline := time.Now().Add(10 * time.Second)
	for {
		events, _ := store.DirectTxn().PropertyValue(system, "events")
		if events.Type() == types.TYPE_LIST && len(events.Elements()) == 2 {
			got := events.Elements()
			if got[0].Str() != "user_connected" || got[1].Str() != "probe" {
				t.Fatalf("events = %v, want user_connected before the line sent after the banner", events)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("events = %v after 10s, want user_connected then probe; output %q", events, transport.writtenLines())
		}
		time.Sleep(5 * time.Millisecond)
	}
}
