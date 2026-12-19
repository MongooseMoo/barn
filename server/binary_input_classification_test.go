package server

import (
	"bufio"
	"io"
	"net"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/command"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// Toast classifies input read while the connection is binary as TASK_BINARY
// before testing the "#$#" and "#$\"" prefixes (tasks.cc enqueue_input_task),
// and only TASK_OOB and TASK_QUOTED are rewritten when dequeued.
func TestBinaryInputKeepsOutOfBandAndQuotePrefixes(t *testing.T) {
	for _, line := range []string{"#$#hello", "#$\"hello"} {
		t.Run(line, func(t *testing.T) {
			p, conn, store := loginTestSetup(t, []string{`return 0;`})
			const player = types.ObjID(2)
			if err := p.connManager.SwitchPlayer(types.ObjID(-conn.ID), player); err != nil {
				t.Fatal(err)
			}
			if ec := store.DirectTxn().DefineProperty(0, "seen_input", dbstore.NewProperty(types.NewStr(""), player, dbstore.PropRead|dbstore.PropWrite, false, true)); ec != types.E_NONE {
				t.Fatal(ec)
			}
			addTestVerb(store, conn.ListenerObject(), "do_command",
				`if (argstr == "await fixture") #0.seen_input = read();`,
				`else #0.seen_input = argstr; endif`,
				`return 1;`)
			addTestVerb(store, conn.ListenerObject(), "do_out_of_band_command",
				`#0.seen_input = "oob:" + argstr;`,
				`return 1;`)
			check := func(route string) {
				t.Helper()
				got, ec := store.DirectTxn().PropertyValue(0, "seen_input")
				if ec != types.E_NONE || !got.Equal(types.NewStr(line)) {
					t.Errorf("%s received %v (%v), want %q", route, got, ec, line)
				}
				if ec := store.DirectTxn().SetPropertyValue(0, "seen_input", types.NewStr("")); ec != types.E_NONE {
					t.Fatal(ec)
				}
			}

			p.processInput(command.InputEvent{ConnID: conn.ID, Player: player, Line: line, IsBinary: true})
			check("command")

			p.processInput(command.InputEvent{ConnID: conn.ID, Player: player, Line: "await fixture"})
			if n := countReadingTasks(p.runtime, player); n != 1 {
				t.Fatalf("waiting readers = %d, want 1", n)
			}
			p.processInput(command.InputEvent{ConnID: conn.ID, Player: player, Line: line, IsBinary: true})
			check("reader")

			lane := &inputLane{ready: make(chan struct{}, 1)}
			lane.enqueue(command.InputEvent{ConnID: conn.ID, Player: player, Line: line, IsBinary: true})
			p.workersMu.Lock()
			p.workers[conn.ID] = lane
			p.workersMu.Unlock()
			if got, ok := p.takePendingInput(player, conn.ID); !ok || got.Line != line {
				t.Errorf("pending read = %q, %v; want %q", got.Line, ok, line)
			}
			lane.enqueue(command.InputEvent{ConnID: conn.ID, Player: player, Line: line, IsBinary: true})
			if got := p.FlushPendingInput(player, conn.ID); len(got) != 1 || got[0] != line {
				t.Errorf("flushed = %q; want [%q]", got, line)
			}
		})
	}
}

// Toast matches the flush command before classifying input (tasks.cc
// new_input_task), so a binary chunk equal to it flushes too.
func TestBinaryChunkMatchingFlushCommandFlushes(t *testing.T) {
	rt, cm, processor := connectionOptionIdentityFixture(t)
	socket, peer := net.Pipe()
	t.Cleanup(func() {
		_ = socket.Close()
		_ = peer.Close()
	})
	conn := cm.NewConnectionFromTransport(NewTCPTransport(socket))
	if err := cm.SwitchPlayer(types.ObjID(-conn.ID), 2); err != nil {
		t.Fatal(err)
	}
	requireConnectionOptionEval(t, rt, `set_connection_option(#2, "binary", 1); return 1;`, "1")

	lines := make(chan string, 16)
	outputDone := make(chan struct{})
	readerDone := make(chan struct{})
	t.Cleanup(func() {
		_ = conn.Close()
		_ = peer.Close()
		for name, done := range map[string]<-chan struct{}{
			"input reader":  readerDone,
			"output reader": outputDone,
		} {
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Errorf("%s did not join after connection close", name)
			}
		}
	})
	go func() {
		defer close(outputDone)
		defer close(lines)
		scanner := bufio.NewScanner(peer)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
	}()
	processor.Start()
	go func() {
		defer close(readerDone)
		processor.HandleConnection(conn)
	}()

	if err := peer.SetWriteDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(peer, ".FlUsH"); err != nil {
		t.Fatal(err)
	}
	select {
	case line, ok := <-lines:
		if want := ">> No pending input to flush..."; !ok || line != want {
			t.Fatalf("binary flush chunk produced %q, open=%v; want %q", line, ok, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("binary flush chunk produced no output")
	}
}
