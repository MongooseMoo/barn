package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/internal/listener"
	"github.com/MongooseMoo/barn/types"
	"github.com/MongooseMoo/turnover"
)

const (
	successorEnv    = "BARN_TEST_SUCCESSOR"     // the directory with the socket
	successorDieEnv = "BARN_TEST_SUCCESSOR_DIE" // where the new process gives up
	successorLogEnv = "BARN_TEST_SUCCESSOR_LOG" // set if both processes have COMMIT_LOG on
)

func upgradeOptions() config.Options {
	options := config.DefaultOptions()
	options.CommitLog.Enabled = os.Getenv(successorLogEnv) != ""
	options.CommitLog.IntervalMS = 5
	return options
}

// TestUpgradeSuccessor is the new process of the tests below.
func TestUpgradeSuccessor(t *testing.T) {
	dir := os.Getenv(successorEnv)
	if dir == "" {
		t.Skip("runs only as another test's process")
	}
	die := os.Getenv(successorDieEnv)
	link := newUpgradeLink(dialUnix(t, dir), turnover.NewLink(dialUnix(t, dir)))
	path, options := filepath.Join(dir, "world.db.new"), upgradeOptions()
	if options.CommitLog.Enabled {
		path = filepath.Join(dir, "world.db") // both processes have one log
	}
	s, err := NewServerWithOptions(path, listener.DefaultSpecs(0), 0, options)
	if err != nil {
		t.Fatal(err)
	}
	if options.CommitLog.Enabled {
		s.predecessor = link
	}
	if err := s.receiveWorld(link); err != nil {
		t.Fatal(err)
	}
	if err := s.LoadDatabase(); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	switch die {
	case "after loading":
		os.Exit(0)
	case "after a connection":
		_ = link.enc.Encode(loadedMessage{true})
		for range s.arriving.Listeners {
			if _, _, err := link.sockets.ReceiveListener(ctx); err != nil {
				t.Fatal(err)
			}
		}
		if _, _, err := link.sockets.Receive(ctx, nil); err != nil {
			t.Fatal(err)
		}
		os.Exit(0)
	}
	start, err := s.receiveSockets(ctx, link)
	if err != nil {
		t.Fatal(err)
	}
	s.runtime.ReleaseStartupFinalization()
	s.input.Start()
	start()
	if err := s.saveFirst(); err != nil {
		t.Fatal(err)
	}
	s.connManager.StartAccepting()
	_, _ = io.Copy(io.Discard, os.Stdin) // until the test is over
	s.stopCommitLog()
	stopServer(t, s)
}

func dialUnix(t *testing.T, dir string) *net.UnixConn {
	t.Helper()
	conn, err := net.Dial("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	return conn.(*net.UnixConn)
}

// lineClient speaks lines over any of the transports.
type lineClient struct {
	name string
	send func(line string) error
	read func() (string, error)
	part func(text string) error // sends less than a line; nil if there is no such thing
}

func (c *lineClient) expect(t *testing.T, want string) {
	t.Helper()
	got, err := c.read()
	if err != nil || got != want {
		t.Fatalf("%s: got %q, %v; want %q", c.name, got, err, want)
	}
}

func streamClient(t *testing.T, name string, conn net.Conn) *lineClient {
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(time.Minute))
	r := bufio.NewReader(conn)
	write := func(text string) error { _, err := io.WriteString(conn, text); return err }
	return &lineClient{name: name, part: write,
		send: func(line string) error { return write(line + "\r\n") },
		read: func() (string, error) {
			line, err := r.ReadString('\n')
			return strings.TrimRight(line, "\r\n"), err
		}}
}

func webSocketClient(t *testing.T, name, url string, mode websocket.CompressionMode) *lineClient {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	conn, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{CompressionMode: mode})
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasSuffix(url, "/telnet") {
		return streamClient(t, name, websocket.NetConn(ctx, conn, websocket.MessageBinary))
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	return &lineClient{name: name,
		send: func(line string) error { return conn.Write(ctx, websocket.MessageText, []byte(line)) },
		read: func() (string, error) {
			_, line, err := conn.Read(ctx)
			return string(line), err
		}}
}

// upgradeServer is a running server with one client on each transport.
type upgradeServer struct {
	*Server
	dir  string
	dial func(name string) *lineClient
}

func startUpgradeServer(t *testing.T) *upgradeServer {
	t.Helper()
	dir, err := os.MkdirTemp("", "barn") // t.TempDir is too long for a socket's name
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	world, err := os.ReadFile(handoverWorld(t))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "world.db")
	if err := os.WriteFile(path, world, 0o600); err != nil {
		t.Fatal(err)
	}
	certificate, key := writeSelfSignedCertificate(t)
	s := loadedServer(t, path, handover{})
	s.connManager.websocketCompression = websocket.CompressionContextTakeover
	if err := s.connManager.BindListeners([]listener.Spec{
		{Protocol: listener.ProtocolTCP, Interface: "127.0.0.1"},
		{Protocol: listener.ProtocolTLS, Interface: "127.0.0.1", TLSCertificatePath: certificate, TLSKeyPath: key},
		{Protocol: listener.ProtocolWebSocket, Interface: "127.0.0.1"},
		{Protocol: listener.ProtocolWebSocket, Interface: "127.0.0.1", Path: "/telnet", WebSocketTelnet: true},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.saveFirst(); err != nil {
		t.Fatal(err)
	}
	s.input.Start()
	s.connManager.StartAccepting()
	port := func(protocol listener.Protocol, path string) string {
		for _, record := range s.connManager.listeners {
			if record.protocol == protocol && record.path == path {
				return fmt.Sprintf("127.0.0.1:%d", record.boundPort)
			}
		}
		t.Fatalf("no %s listener", protocol)
		return ""
	}
	addresses := map[string]string{
		"tcp": port(listener.ProtocolTCP, ""), "tls": port(listener.ProtocolTLS, ""),
		"ws": port(listener.ProtocolWebSocket, "/"), "wstelnet": port(listener.ProtocolWebSocket, "/telnet"),
	}
	u := &upgradeServer{Server: s, dir: dir}
	u.dial = func(name string) *lineClient {
		t.Helper()
		overTLS := func(config *tls.Config) *lineClient {
			config.InsecureSkipVerify = true
			conn, err := tls.Dial("tcp", addresses["tls"], config)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			return streamClient(t, name, conn)
		}
		switch name {
		case "tls1.2":
			return overTLS(&tls.Config{MaxVersion: tls.VersionTLS12})
		case "tls1.3":
			return overTLS(&tls.Config{MinVersion: tls.VersionTLS13})
		case "tls-cbc":
			return overTLS(&tls.Config{MaxVersion: tls.VersionTLS12, CipherSuites: []uint16{
				tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA, tls.TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA}})
		case "ws":
			return webSocketClient(t, name, "ws://"+addresses["ws"]+"/", websocket.CompressionContextTakeover)
		case "wstelnet":
			return webSocketClient(t, name, "ws://"+addresses["wstelnet"]+"/telnet", websocket.CompressionDisabled)
		}
		conn, err := net.Dial("tcp", addresses["tcp"])
		if err != nil {
			t.Fatal(err)
		}
		return streamClient(t, name, conn)
	}
	return u
}

func (u *upgradeServer) login(t *testing.T, name string, player types.ObjID) *lineClient {
	t.Helper()
	c := u.dial(name)
	if err := c.send(fmt.Sprintf("connect #%d", player)); err != nil {
		t.Fatal(err)
	}
	c.expect(t, "*** Connected ***")
	return c
}

// upgrade starts a new process and hands u over to it.
func (u *upgradeServer) upgrade(t *testing.T, die string) error {
	t.Helper()
	socket, err := net.Listen("unix", filepath.Join(u.dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = socket.Close() }()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(executable, "-test.run=^TestUpgradeSuccessor$", "-test.timeout=60s")
	cmd.Env = append(os.Environ(), successorEnv+"="+u.dir, successorDieEnv+"="+die)
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		if err := cmd.Wait(); err != nil || t.Failed() {
			t.Errorf("new process: %v\n%s", err, output.String())
		}
	})
	accept := func() *net.UnixConn {
		conn, err := socket.Accept()
		if err != nil {
			t.Fatal(err)
		}
		return conn.(*net.UnixConn)
	}
	control := accept()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	return u.giveWay(ctx, newUpgradeLink(control, turnover.NewLink(accept())))
}

var movableClients = []string{"tcp", "tls1.2", "tls1.3", "ws", "wstelnet"}

func TestUpgradeKeepsEveryConnection(t *testing.T) {
	u := startUpgradeServer(t)

	// Player 2 is asked for a name and has typed half of it.
	asked := u.login(t, "tcp", 2)
	if err := asked.send("ask"); err != nil {
		t.Fatal(err)
	}
	asked.expect(t, "name?")
	if err := asked.part("Fr"); err != nil {
		t.Fatal(err)
	}

	// One client on each transport is silent throughout.
	var idle []*lineClient
	for i, name := range movableClients {
		idle = append(idle, u.login(t, name, types.ObjID(8+i)))
	}

	// The others send numbered lines all the time and must get every answer.
	stop := make(chan struct{})
	type result struct {
		name  string
		lines int
		err   error
	}
	results := make(chan result)
	for i, name := range movableClients {
		c := u.login(t, name, types.ObjID(3+i))
		go func() {
			for n := 0; ; n++ {
				line := fmt.Sprintf("echo %d", n)
				select {
				case <-stop:
					line = "echo end"
				default:
				}
				if err := c.send(line); err != nil {
					t.Errorf("%s: send %d: %v", name, n, err)
					return
				}
				if line == "echo end" {
					return
				}
				time.Sleep(200 * time.Microsecond)
			}
		}()
		go func() {
			for n := 0; ; n++ {
				got, err := c.read()
				if err == nil && got == "end" {
					results <- result{name, n, nil}
					return
				}
				if err != nil || got != fmt.Sprint(n) {
					results <- result{name, n, fmt.Errorf("line %d: got %q, %v", n, got, err)}
					return
				}
			}
		}()
	}
	time.Sleep(100 * time.Millisecond)
	if err := u.upgrade(t, ""); err != nil {
		t.Fatal(err)
	}
	stopServer(t, u.Server) // whoever answers from here on is the new process
	time.Sleep(100 * time.Millisecond)
	close(stop)
	for range movableClients {
		r := <-results
		if r.err != nil {
			t.Errorf("%s: %v", r.name, r.err)
		}
		t.Logf("%s: %d lines", r.name, r.lines)
	}
	if err := asked.send("ed"); err != nil {
		t.Fatal(err)
	}
	asked.expect(t, "hello Fred")
	for _, c := range idle {
		if err := c.send("echo awake"); err != nil {
			t.Fatal(err)
		}
		c.expect(t, "awake")
	}
	for i, name := range movableClients {
		c := u.login(t, name, types.ObjID(lastTestPlayer-i))
		if err := c.send("echo new"); err != nil {
			t.Fatal(err)
		}
		c.expect(t, "new")
	}
}

// After an upgrade a crash loses nothing that was logged by either process.
func TestUpgradeKeepsTheCommitLog(t *testing.T) {
	t.Setenv(successorLogEnv, "1")
	u := startUpgradeServer(t)
	path := filepath.Join(u.dir, "world.db")
	c := u.login(t, "tcp", 2)
	recovered := func(want int64) {
		t.Helper()
		if err := c.send("bump"); err != nil {
			t.Fatal(err)
		}
		c.expect(t, fmt.Sprint(want))
		// Only copies during which no file changed are what a crash leaves.
		files := func() (list string) {
			names, _ := filepath.Glob(path + ".*")
			logs, _ := filepath.Glob(filepath.Join(path+".commitlog", "*"))
			for _, name := range append(names, logs...) {
				if info, err := os.Stat(name); err == nil {
					list += fmt.Sprintln(name, info.Size(), info.ModTime().UnixNano())
				}
			}
			return list
		}
		var got types.Value
		for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			crashed := filepath.Join(t.TempDir(), "crashed.db")
			before := files()
			if tryCrashCopy(path, crashed) != nil || files() != before {
				continue
			}
			s := loggedServer(t, crashed, false)
			got, _ = s.store.DirectTxn().PropertyValue(0, "count")
			stopLoggedServer(s)
			if got.Int() == want {
				return
			}
		}
		t.Fatalf("recovered count %v, want %d", got, want)
	}
	recovered(1)
	if err := u.upgrade(t, "after loading"); err == nil {
		t.Fatal("the upgrade succeeded")
	}
	recovered(2)
	if err := u.upgrade(t, ""); err != nil {
		t.Fatal(err)
	}
	stopServer(t, u.Server)
	recovered(3)
}

func TestUpgradeThatFailsLeavesTheOldServerRunning(t *testing.T) {
	for _, when := range []string{"after loading", "after a connection"} {
		t.Run(when, func(t *testing.T) {
			u := startUpgradeServer(t)
			defer stopServer(t, u.Server)
			var clients []*lineClient
			for i, name := range movableClients {
				clients = append(clients, u.login(t, name, types.ObjID(3+i)))
			}
			if err := u.upgrade(t, when); err == nil {
				t.Fatal("the upgrade succeeded")
			}
			if when == "after a connection" {
				clients = clients[1:] // it went down with the new process
			}
			for _, c := range clients {
				if err := c.send("echo still here"); err != nil {
					t.Fatal(err)
				}
				c.expect(t, "still here")
			}
			for i, name := range movableClients {
				c := u.login(t, name, types.ObjID(lastTestPlayer-i))
				if err := c.send("echo new"); err != nil {
					t.Fatal(err)
				}
				c.expect(t, "new")
			}
		})
	}
}

func TestOldTLSClientIsServedThoughItCannotMove(t *testing.T) {
	u := startUpgradeServer(t)
	defer stopServer(t, u.Server)
	c := u.login(t, "tls-cbc", 2)
	if err := c.send("echo cbc"); err != nil {
		t.Fatal(err)
	}
	c.expect(t, "cbc")
	for _, conn := range u.connManager.connectionsByID() {
		if _, err := conn.movable(); !errors.Is(err, errCannotMove) {
			t.Errorf("movable: %v", err)
		}
	}
}
