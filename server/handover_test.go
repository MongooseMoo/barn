package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	dbformat "github.com/MongooseMoo/barn/db/format"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/internal/listener"
	"github.com/MongooseMoo/barn/types"
)

const lastTestPlayer = 20

// handoverWorld writes a database whose players from 2 on have commands to test
// with, and returns its path.
func handoverWorld(t *testing.T) string {
	t.Helper()
	store := dbstore.NewStore()
	addTestObject(t, store, 0, dbstore.FlagWizard)
	for id := types.ObjID(1); id <= lastTestPlayer; id++ {
		addTestObject(t, store, id, dbstore.FlagUser|dbstore.FlagWizard|dbstore.FlagProgrammer)
	}
	addTestVerb(store, 0, "do_login_command",
		`if (args && args[1] == "connect")`, `  return toobj(args[2]);`, `endif`,
		`if (args)`, `  notify(player, "password?");`, `  word = read();`, `  notify(player, "got " + word);`, `  switch_player(player, #1);`, `endif`)
	if code := store.DirectTxn().DefineProperty(0, "count", dbstore.NewProperty(types.NewInt(0), 2, 0, false, true)); code != types.E_NONE {
		t.Fatal(code)
	}
	for name, code := range map[string][]string{
		"ask":  {`notify(player, "name?");`, `name = read();`, `notify(player, "hello " + name);`},
		"echo": {`notify(player, argstr);`},
		"bump": {`#0.count = #0.count + 1;`, `notify(player, tostr(#0.count));`},
		"tick": {`fork (0)`, `  while (1)`, `    #0.count = #0.count + 1;`, `    suspend(0);`, `  endwhile`, `endfork`, `notify(player, "ticking");`},
	} {
		for id := types.ObjID(2); id <= lastTestPlayer; id++ {
			store.AddVerb(id, dbstore.NewVerb([]string{name}, 2, dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
				dbstore.VerbArgs{This: "any", Prep: "any", That: "any"}, code))
		}
	}
	path := filepath.Join(t.TempDir(), "world.db")
	written, _ := saveStore(t, store, path)
	if err := os.WriteFile(path, written, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func saveStore(t *testing.T, store *dbstore.Store, path string) ([]byte, error) {
	t.Helper()
	checkpoint, err := dbformat.BeginCheckpoint(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = checkpoint.Close() }()
	if err := errors.Join(checkpoint.Capture(store, nil, nil, nil), checkpoint.Serialize(), checkpoint.Publish()); err != nil {
		t.Fatal(err)
	}
	return os.ReadFile(path + ".new")
}

func loadedServer(t *testing.T, path string, arriving handover) *Server {
	t.Helper()
	s, err := NewServerWithOptions(path, listener.DefaultSpecs(0), 0, upgradeOptions())
	if err != nil {
		t.Fatal(err)
	}
	s.arriving = arriving
	if err := s.LoadDatabase(); err != nil {
		t.Fatal(err)
	}
	s.runtime.ReleaseStartupFinalization()
	return s
}

func stopServer(t *testing.T, s *Server) {
	t.Helper()
	s.cancel()
	s.connManager.CloseConnections("test over")
	s.input.Stop()
	s.runtime.Stop()
	if err := s.runtime.Session().Close(); err != nil {
		t.Error(err)
	}
}

type testClient struct {
	t      *testing.T
	socket net.Conn
	lines  *bufio.Reader
}

func (c *testClient) send(text string) {
	c.t.Helper()
	if _, err := io.WriteString(c.socket, text); err != nil {
		c.t.Fatal(err)
	}
}

func (c *testClient) expect(want string) {
	c.t.Helper()
	_ = c.socket.SetReadDeadline(time.Now().Add(10 * time.Second))
	got, err := c.lines.ReadString('\n')
	if err != nil || got != want+"\r\n" {
		c.t.Fatalf("client got %q, %v; want %q", got, err, want)
	}
}

func (s *Server) count(t *testing.T) int64 {
	t.Helper()
	property, code := s.store.DirectTxn().FindProperty(0, "count")
	if code != types.E_NONE {
		t.Fatal(code)
	}
	return property.Value.Int()
}

func TestHandoverCarriesOnWhereTheOldServerStopped(t *testing.T) {
	for _, refused := range []bool{false, true} {
		t.Run(fmt.Sprintf("refused=%v", refused), func(t *testing.T) {
			path := handoverWorld(t)
			old := loadedServer(t, path, handover{})
			old.input.Start()
			oldStopped := false
			defer func() {
				if !oldStopped {
					stopServer(t, old)
				}
			}()
			connect := func(id int64, player types.ObjID) *testClient {
				socket, client := socketPair(t)
				conn, err := old.connManager.restoreConnection(arrivedSocket{conn: socket}, connectionState{ID: id, Player: player, LoggedIn: player > 0,
					Current: player > 0, PrintMessages: true})
				if err != nil {
					t.Fatal(err)
				}
				old.connManager.serve(conn)
				return &testClient{t, client, bufio.NewReader(client)}
			}
			asked, queued, login := connect(2, 2), connect(3, 3), connect(4, -1)
			asked.send("ask\n")
			asked.expect("name?")
			login.send("me\n")
			login.expect("password?")
			queued.send("tick\n")
			queued.expect("ticking")
			old.runtime.Session().RestoreConnectionOptions(3, map[string]types.Value{
				"flush-command": types.NewStr(".f"), "disable-oob": types.NewInt(1)})
			// A player without a connection has a line that hold-input keeps.
			forced := old.input.addOfflineLine(5)
			old.input.offlineMu.Lock()
			old.input.offline[5].hold = true
			old.input.offlineMu.Unlock()
			old.input.ForceInput(5, "held", false, nil)
			forced()

			// Hold the lanes early, so that the commands below wait in one.
			old.input.holding.Store(true)
			queued.send("echo one\necho two\necho thr")
			for deadline := time.Now().Add(5 * time.Second); len(old.input.waitingLines()[3]) != 2; time.Sleep(time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("lines never waited: %+v", old.input.waitingLines())
				}
			}
			asked.send("Q") // half of an answer

			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			refusal := errors.New("refused")
			var arriving handover
			sockets := make(map[int64]arrivedSocket)
			err := old.handOver(ctx, func(state handover, _ []*listenerRecord, connections []*Connection) error {
				if refused {
					return refusal
				}
				var encoded bytes.Buffer
				if err := gob.NewEncoder(&encoded).Encode(state); err != nil {
					return err
				}
				for _, conn := range connections {
					sockets[conn.ID] = arrivedSocket{conn: conn.transport.(*TCPTransport).conn}
				}
				return gob.NewDecoder(&encoded).Decode(&arriving)
			})
			serving := old
			if refused {
				if !errors.Is(err, refusal) {
					t.Fatalf("handOver: %v", err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if len(sockets) != 3 {
					t.Fatalf("%d connections moved", len(sockets))
				}
				before := old.count(t)
				serving = loadedServer(t, path+".new", arriving)
				defer stopServer(t, serving)
				start := serving.arrive(sockets)
				serving.input.Start()
				start()
				if after := old.count(t); after != before {
					t.Errorf("the old server ran on: count went from %d to %d", before, after)
				}
			}

			asked.send("\n")
			asked.expect("hello Q")
			login.send("secret\n")
			login.expect("got secret")
			queued.send("ee\n")
			for _, want := range []string{"one", "two", "three"} {
				queued.expect(want)
			}
			// The background task still runs.
			start := serving.count(t)
			for deadline := time.Now().Add(5 * time.Second); serving.count(t) <= start; time.Sleep(time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("the background task stopped")
				}
			}
			options := serving.runtime.Session().ConnectionOptionState(3)
			if options["flush-command"].Str() != ".f" || options["disable-oob"].Int() != 1 {
				t.Errorf("options: %v", options)
			}
			if held := serving.input.FlushPendingInput(5, 0); len(held) != 1 || held[0] != "held" {
				t.Errorf("held lines: %q", held)
			}
			if !refused {
				// Stopping the old server must not reach the moved connections.
				before := old.count(t)
				old.input.Stop()
				old.runtime.Stop()
				oldStopped = true
				if after := old.count(t); after != before {
					t.Errorf("the old server ran while stopping")
				}
				asked.send("echo still here\n")
				asked.expect("still here")
			}
		})
	}
}

// A connection can break while it moves, when the old server has already said
// that a task waits for its input.
func TestLostConnectionIsGoneForTheNewServer(t *testing.T) {
	path := handoverWorld(t)
	old := loadedServer(t, path, handover{})
	defer stopServer(t, old)
	old.input.Start()
	socket, client := socketPair(t)
	conn, err := old.connManager.restoreConnection(arrivedSocket{conn: socket}, connectionState{ID: 2, Player: 2, LoggedIn: true, Current: true})
	if err != nil {
		t.Fatal(err)
	}
	old.connManager.serve(conn)
	asked := &testClient{t, client, bufio.NewReader(client)}
	asked.send("ask\n")
	asked.expect("name?")
	var arriving handover
	if err := old.handOver(t.Context(), func(state handover, _ []*listenerRecord, _ []*Connection) error {
		arriving = state
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	next := loadedServer(t, path+".new", arriving)
	defer stopServer(t, next)
	waiting := func() int {
		_, suspended := next.runtime.TaskSnapshots()
		return len(engine.ReadingTasks(suspended))
	}
	if n := waiting(); n != 1 {
		t.Fatalf("%d tasks wait for input", n)
	}
	next.arrive(nil)
	if lost := next.dropLost(); lost != 1 {
		t.Errorf("%d connections lost", lost)
	}
	next.input.Start()
	for deadline := time.Now().Add(5 * time.Second); waiting() > 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("a task still waits for the lost connection")
		}
	}
}
