package server

import (
	"bytes"
	"context"
	"encoding/gob"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"reflect"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/command"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// readingServer has a connection manager whose input is queued and not run.
func readingServer(t *testing.T) (*ConnectionManager, *InputProcessor) {
	t.Helper()
	store := dbstore.NewStore()
	addTestObject(t, store, 0, dbstore.FlagWizard)
	runtime := engine.NewRuntime(store)
	t.Cleanup(runtime.Stop)
	cm, p := NewConnectionManager(0), NewInputProcessor(store, runtime)
	p.SetConnectionManager(cm)
	return cm, p
}

// move pauses conn, sends its state through gob, and serves its socket from
// a new connection manager.
func move(t *testing.T, conn *Connection, current bool) (*Connection, *InputProcessor) {
	return moveDuring(t, conn, current, nil)
}

func moveDuring(t *testing.T, conn *Connection, current bool, during func()) (*Connection, *InputProcessor) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := conn.pauseReader(ctx); err != nil {
		t.Fatal(err)
	}
	state, err := conn.state(current)
	if err != nil {
		t.Fatal(err)
	}
	var encoded bytes.Buffer
	if err := gob.NewEncoder(&encoded).Encode(state); err != nil {
		t.Fatal(err)
	}
	var decoded connectionState
	if err := gob.NewDecoder(&encoded).Decode(&decoded); err != nil {
		t.Fatal(err)
	}
	if during != nil {
		during()
	}
	conn.resumeReader(false)
	cm, p := readingServer(t)
	moved, err := cm.restoreConnection(arrivedSocket{conn: conn.transport.(*TCPTransport).conn}, decoded)
	if err != nil {
		t.Fatal(err)
	}
	cm.serve(moved)
	return moved, p
}

func socketPair(t *testing.T) (server, client net.Conn) {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	client, err = net.Dial("tcp4", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	server, err = listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close(); _ = server.Close() })
	return server, client
}

type readInput struct {
	line      string
	outOfBand bool
}

// TestMovedConnectionReadsWhatAnUnmovedOneReads cuts a random telnet stream at
// random places and moves the connection at each cut.
func TestMovedConnectionReadsWhatAnUnmovedOneReads(t *testing.T) {
	pieces := []string{"look", " ", "say hi", "\r\n", "\n", "\r", "\t", "\x01", "\xe9\xff\xff", "\xff\xf1", "\xff\xfd\x01",
		"\xff\xfa\x18\x00xterm\xff\xff\xff\xf0", "caf\xc3\xa9"}
	for seed := range uint64(30) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			random := rand.New(rand.NewPCG(seed, 2))
			var stream []byte
			for range 60 {
				stream = append(stream, pieces[random.IntN(len(pieces))]...)
			}
			stream = append(stream, "\nthe end\n"...)

			var want []readInput
			whole := NewTCPTransport(readOnly{bytes.NewReader(stream)})
			for {
				line, outOfBand, err := whole.ReadInput()
				if err != nil {
					break
				}
				want = append(want, readInput{line, outOfBand})
			}

			socket, client := socketPair(t)
			cm, p := readingServer(t)
			conn, err := cm.restoreConnection(arrivedSocket{conn: socket}, connectionState{ID: 7, Player: -1})
			if err != nil {
				t.Fatal(err)
			}
			cm.serve(conn)
			var got []readInput
			take := func(wait time.Duration) bool {
				select {
				case input := <-p.inputQueue:
					if input.IsDisconnect {
						t.Error("the connection disconnected")
						return false
					}
					got = append(got, readInput{input.Line, input.IsOutOfBand})
					input.Complete()
					return true
				case <-time.After(wait):
					return false
				}
			}
			for len(stream) > 0 {
				n := 1 + random.IntN(min(len(stream), 25))
				if _, err := client.Write(stream[:n]); err != nil {
					t.Fatal(err)
				}
				stream = stream[n:]
				if random.IntN(2) == 0 {
					for take(2 * time.Millisecond) {
					}
				}
				old := p
				conn, p = move(t, conn, false)
				for len(old.inputQueue) > 0 { // queued before the move
					input := <-old.inputQueue
					got = append(got, readInput{input.Line, input.IsOutOfBand})
				}
			}
			for !sameInputStreams(got, want) && take(5*time.Second) {
			}
			take(2 * time.Millisecond) // nothing more may come
			if !sameInputStreams(got, want) {
				t.Errorf("moved connection read\n%+v\nwant\n%+v", got, want)
			}
		})
	}
}

type readOnly struct{ io.Reader }

func (readOnly) Write(p []byte) (int, error)      { return len(p), nil }
func (readOnly) Close() error                     { return nil }
func (readOnly) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (readOnly) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (readOnly) SetDeadline(time.Time) error      { return nil }
func (readOnly) SetReadDeadline(time.Time) error  { return nil }
func (readOnly) SetWriteDeadline(time.Time) error { return nil }

func TestRestoreConnectionIdentity(t *testing.T) {
	for _, login := range []bool{false, true} {
		t.Run(fmt.Sprintf("login=%t", login), func(t *testing.T) {
			socket, _ := socketPair(t)
			old, _ := readingServer(t)
			c := old.NewConnectionFromTransport(NewTCPTransport(socket))
			initial := types.ObjID(-c.ID)
			active := initial
			if login {
				active = 9
				if err := old.SwitchPlayer(initial, active); err != nil {
					t.Fatal(err)
				}
			}
			state, err := c.state(old.isCurrent(c))
			if err != nil {
				t.Fatal(err)
			}
			next, p := readingServer(t)
			moved, err := next.restoreConnection(arrivedSocket{conn: socket}, state)
			if err != nil {
				t.Fatal(err)
			}
			if next.ConnectionCount() != 1 || next.GetConnection(active) != moved || (login && next.GetConnection(initial) != nil) {
				t.Errorf("before=%v after=%v count=%d", old.ConnectedPlayers(true), next.ConnectedPlayers(true), next.ConnectionCount())
			}
			p.processDisconnect(command.InputEvent{ConnID: moved.ID})
			if next.GetConnection(initial) != nil || next.GetConnection(active) != nil {
				t.Errorf("closed connection still registered: %v", next.playerConns)
			}
		})
	}
}

func TestConnectionLifecycleAcrossHandover(t *testing.T) {
	type registrations struct {
		players, all []types.ObjID
		count        int64
		lookup       map[types.ObjID]int64
	}
	run := func(transfer bool) []registrations {
		cm, p := readingServer(t)
		socket, _ := socketPair(t)
		c := cm.NewConnectionFromTransport(NewTCPTransport(socket))
		var trace []registrations
		record := func(move bool) {
			if transfer && move {
				state, err := c.state(cm.isCurrent(c))
				if err != nil {
					t.Fatal(err)
				}
				next, processor := readingServer(t)
				next.nextConnID = cm.nextConnID
				c, err = next.restoreConnection(arrivedSocket{conn: socket}, state)
				if err != nil {
					t.Fatal(err)
				}
				cm, p = next, processor
			}
			r := registrations{cm.ConnectedPlayers(false), cm.ConnectedPlayers(true), cm.ConnectionCount(), make(map[types.ObjID]int64)}
			for _, key := range []types.ObjID{-2, -3, 9, 10} {
				if conn := cm.GetConnection(key); conn != nil {
					r.lookup[key] = conn.(*Connection).ID
				}
			}
			trace = append(trace, r)
		}
		record(true)
		p.loginPlayer(c, 9, false)
		record(true)
		if err := cm.SwitchPlayer(9, 10); err != nil {
			t.Fatal(err)
		}
		record(true)
		record(true)
		old := c.ID
		socket, _ = socketPair(t)
		c = cm.NewConnectionFromTransport(NewTCPTransport(socket))
		p.loginPlayer(c, 10, false)
		record(false)
		p.processDisconnect(command.InputEvent{ConnID: old})
		record(false)
		if cm.GetConnection(types.ObjID(-old)) != nil || cm.GetConnection(9) != nil || cm.GetConnection(10) != c {
			t.Errorf("disconnect old: expected only replacement %d, got %+v", c.ID, trace[len(trace)-1])
		}
		record(true)
		if cm.GetConnection(10) != c {
			t.Fatal("lost replacement connection")
		}
		p.processDisconnect(command.InputEvent{ConnID: c.ID})
		record(false)
		return trace
	}
	want, got := run(false), run(true)
	for i, step := range []string{"pre-login", "login", "switch", "repeat", "replace", "disconnect old", "move replacement", "disconnect replacement"} {
		if !reflect.DeepEqual(want[i], got[i]) {
			t.Errorf("%s: uninterrupted=%+v transferred=%+v", step, want[i], got[i])
		}
	}
}

func TestMovedConnectionKeepsItsStateAndItsWaitingInput(t *testing.T) {
	wantLines, wantReply := bufferedExchange(t, false)
	gotLines, gotReply := bufferedExchange(t, true)
	if !reflect.DeepEqual(gotLines, wantLines) || gotReply != wantReply {
		t.Errorf("uninterrupted lines=%q reply=%q, transferred lines=%q reply=%q", wantLines, wantReply, gotLines, gotReply)
	}
}

func bufferedExchange(t *testing.T, transfer bool) ([]string, string) {
	t.Helper()
	socket, client := socketPair(t)
	cm, p := readingServer(t)
	now := time.Now().Round(0)
	handled := ""
	state := connectionState{
		ID: 9, LocalAddr: "10.0.0.1:7777", Player: 5, LoggedIn: true, Current: true, HookSet: true, DisconnectHook: handled,
		OutputPrefix: "<\xff", OutputSuffix: ">", ResolvedName: "host", ProxiedIP: "10.1.1.1", LoginTime: now, LastInput: now,
		Programming:    &programmingMode{Player: 5, Target: 6, Verb: "x", Lines: []string{"a\xfe"}, Bytes: 2},
		ListenerObject: 3, ListenerPort: 23, ListenerPortSet: true, PrintMessages: true, Outbound: true,
		LoginTaskID: 11, LastInputTaskID: 12,
		Output: []outputState{{Player: 5, Message: "held\xff", NoFlush: true, NoNewline: true}},
	}
	conn, err := cm.restoreConnection(arrivedSocket{conn: socket}, state)
	if err != nil {
		t.Fatal(err)
	}
	cm.serve(conn)
	// One more line than the input buffer admits: the reader holds it.
	var want []string
	for i := range maxPendingTransportInputs + 2 {
		line := fmt.Sprintf("line %d", i)
		want = append(want, line)
		if _, err := fmt.Fprintf(client, "%s\n", line); err != nil {
			t.Fatal(err)
		}
	}
	for deadline := time.Now().Add(5 * time.Second); !conn.InputSuspended(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the reader never waited for room")
		}
	}
	during := func() {
		if _, err := fmt.Fprintln(client, "during transfer"); err != nil {
			t.Fatal(err)
		}
		want = append(want, "during transfer")
	}
	moved, next := conn, p
	if transfer {
		moved, next = moveDuring(t, conn, cm.isCurrent(conn), during)
	} else {
		during()
	}
	if moved.ID != 9 || next.connManager.playerConns[5] != moved {
		t.Error("the connection is not registered as it was")
	}
	var got []string
	for transfer && len(p.inputQueue) > 0 {
		got = append(got, (<-p.inputQueue).Line)
	}
	for len(got) < len(want) {
		select {
		case input := <-next.inputQueue:
			got = append(got, input.Line)
			input.Complete()
		case <-time.After(5 * time.Second):
			t.Fatalf("read %q, want %q", got, want)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("read %q, want %q", got, want)
	}
	if _, err := fmt.Fprintln(client, "after transfer"); err != nil {
		t.Fatal(err)
	}
	select {
	case input := <-next.inputQueue:
		input.Complete()
		if input.Line != "after transfer" {
			t.Fatalf("extra line after transfer: %q", input.Line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no line after transfer")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := moved.pauseReader(ctx); err != nil {
		t.Fatal(err)
	}
	after, err := moved.state(true)
	if err != nil {
		t.Fatal(err)
	}
	after.LastInput, after.Input = state.LastInput, state.Input // these did change
	if !reflect.DeepEqual(after, state) {
		t.Errorf("state after the move:\n%+v\nwant\n%+v", after, state)
	}
	if moved.outputBytes != len("held\xff") {
		t.Errorf("%d bytes of held output", moved.outputBytes)
	}

	// A pause that is called off leaves the connection reading.
	moved.resumeReader(true)
	if err := moved.SendNotification(task.PendingNotification{Message: "out", NoNewline: true}); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, len("held\xffout"))
	if err := client.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(client, reply); err != nil || string(reply) != "held\xffout" {
		t.Errorf("client got %q, %v", reply, err)
	}
	if _, err := io.WriteString(client, "after\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case input := <-next.inputQueue:
		if input.Line != "after" {
			t.Errorf("read %q after the pause", input.Line)
		}
	case <-time.After(5 * time.Second):
		t.Error("nothing was read after the pause")
	}
	return got, string(reply)
}
