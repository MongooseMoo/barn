package server

import (
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/internal/listener"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestBootPlayerListenerMessages(t *testing.T) {
	const response = "application-response"
	for _, test := range []struct {
		name          string
		startup       bool
		object        types.ObjID
		printMessages bool
		bootMessage   types.Value
		want          string
	}{
		{name: "CLI default", startup: true, bootMessage: types.None, want: response + "*** Disconnected ***\r\n"},
		{name: "quiet system listener", bootMessage: types.None, want: response},
		{name: "quiet custom listener", object: 10, bootMessage: types.NewStr("hidden"), want: response},
		{name: "custom boot string", object: 10, printMessages: true, bootMessage: types.NewStr("goodbye"), want: response + "goodbye\r\n"},
		{name: "custom boot list", object: 10, printMessages: true, bootMessage: types.NewList([]types.Value{types.NewStr("one"), types.NewInt(2), types.NewStr("three")}), want: response + "one\r\nthree\r\n"},
		{name: "empty boot list", object: 10, printMessages: true, bootMessage: types.NewEmptyList(), want: response},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := dbstore.NewStore()
			addTestObject(t, store, 0, dbstore.FlagWizard)
			if test.object != 0 {
				addTestObject(t, store, test.object, 0)
			}
			if !test.bootMessage.IsNone() {
				txn := store.DirectTxn()
				for name, value := range map[string]types.Value{
					"server_options": types.NewObj(test.object),
					"boot_msg":       test.bootMessage,
				} {
					if code := txn.DefineProperty(test.object, name, dbstore.NewProperty(value, 0, dbstore.PropRead, false, true)); code != types.E_NONE {
						t.Fatalf("define %s: %v", name, code)
					}
				}
			}

			cm := NewConnectionManager(0)
			processor := &InputProcessor{store: store}
			processor.SetConnectionManager(cm)
			accepted := make(chan *Connection, 1)
			cm.setConnectionHandler(func(conn *Connection) { accepted <- conn })
			t.Cleanup(cm.CloseListeners)
			spec := listener.Spec{Protocol: listener.ProtocolTCP, Interface: "127.0.0.1", Object: test.object, PrintMessages: test.printMessages}
			var port int64
			if test.startup {
				if err := cm.BindListeners([]listener.Spec{spec}); err != nil {
					t.Fatal(err)
				}
				cm.StartAccepting()
				port = int64(cm.GetListenPort())
			} else {
				desc, err := cm.AddListener(spec)
				if err != nil {
					t.Fatal(err)
				}
				cm.mu.Lock()
				port = cm.listeners[listenerKeyFromDescriptor(desc)].boundPort
				cm.mu.Unlock()
			}
			deadline := time.Now().Add(3 * time.Second)
			peer, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.FormatInt(port, 10)), time.Until(deadline))
			if err != nil {
				t.Fatal(err)
			}
			defer peer.Close()
			if err := peer.SetDeadline(deadline); err != nil {
				t.Fatal(err)
			}
			select {
			case conn := <-accepted:
				defer conn.Close()
				if got, want := conn.LocalAddr(), peer.RemoteAddr().String(); got != want {
					t.Fatalf("accepted socket endpoint = %q, want %q", got, want)
				}
				note := task.PendingNotification{Message: response, NoFlush: true, NoNewline: true}
				if err := conn.SendNotification(note); err != nil {
					t.Fatal(err)
				}
				if err := cm.BootPlayer(types.ObjID(-conn.ID)); err != nil {
					t.Fatal(err)
				}
				if hook := conn.getDisconnectHook(); hook != "user_disconnected" {
					t.Fatalf("disconnect hook = %q, want user_disconnected", hook)
				}
			case <-time.After(time.Until(deadline)):
				t.Fatal("listener did not accept peer")
			}
			got, err := io.ReadAll(peer)
			if err != nil || string(got) != test.want {
				t.Fatalf("peer bytes = %q, error %v, want %q then EOF", got, err, test.want)
			}
		})
	}
}
