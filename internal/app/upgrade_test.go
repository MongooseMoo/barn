package app

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/db/format"
	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/server"
	"github.com/MongooseMoo/barn/types"
)

const (
	upgradeDirEnv = "BARN_TEST_UPGRADE_DIR"
)

// TestUpgradeServerProcess is the server of the tests below, started the same
// way each time.
func TestUpgradeServerProcess(t *testing.T) {
	dir := os.Getenv(upgradeDirEnv)
	if dir == "" {
		t.Skip("runs only as another test's process")
	}
	server.DetachIfAsked()
	if _, err := os.Stat(filepath.Join(dir, "systemd")); err == nil {
		t.Setenv("SYSTEMD_EXEC_PID", fmt.Sprint(os.Getpid()))
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	listens, err := os.ReadFile(filepath.Join(dir, "listen"))
	if err != nil {
		t.Fatal(err)
	}
	operator, err := os.ReadFile(filepath.Join(dir, "operator"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	cfg.DatabasePath = filepath.Join(dir, "world.db")
	cfg.Listen = strings.Fields(string(listens))
	cfg.LogDir, cfg.DebugAddr, cfg.OperatorAddr = "", "off", string(operator)
	if _, err := os.Stat(filepath.Join(dir, "fail")); err == nil {
		cfg.AfterLoad = func(*server.Server) error { return errors.New("told to fail") }
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin) // until the test is over
		cancel()
	}()
	if err := Run(ctx, cfg, nil, nil); err != nil {
		t.Fatal(err)
	}
}

// upgradeWorld is a database with a server's startup arguments beside it.
type upgradeWorld struct {
	t         *testing.T
	dir       string
	addresses []string // tcp, tls, a second tcp
	operator  string
}

func newUpgradeWorld(t *testing.T) *upgradeWorld {
	t.Helper()
	dir, err := os.MkdirTemp("", "barn") // t.TempDir is too long for a socket's name
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	s := store.NewStore()
	for id := types.ObjID(0); id < 6; id++ {
		b := store.NewObjectBuilder(id)
		b.SetOwner(2)
		b.SetLocation(types.ObjNothing)
		b.SetFlags(store.FlagWizard | store.FlagProgrammer | store.FlagUser)
		if err := s.Add(b.Build()); err != nil {
			t.Fatal(err)
		}
	}
	if code := s.DirectTxn().DefineProperty(0, "log", store.NewProperty(types.NewStr(""), 2, 0, false, true)); code != types.E_NONE {
		t.Fatal(code)
	}
	verb := func(object types.ObjID, name, args string, code ...string) {
		s.AddVerb(object, store.NewVerb([]string{name}, 2, store.VerbRead|store.VerbExecute|store.VerbDebug,
			store.VerbArgs{This: args, Prep: strings.Replace(args, "this", "none", 1), That: args}, code))
	}
	verb(0, "do_login_command", "this", `if (args && args[1] == "connect")`, `  return toobj(args[2]);`, `endif`)
	verb(0, "server_started", "this", `#0.log = #0.log + " started";`)
	verb(0, "user_disconnected", "this", `if (toint(args[1]) > 0)`, `  #0.log = #0.log + " lost" + tostr(args[1]);`, `endif`)
	for id := types.ObjID(2); id < 6; id++ {
		verb(id, "log", "any", `notify(player, "log:" + #0.log);`)
		verb(id, "deaf", "any", `unlisten(["protocol" -> "tls", "port" -> toint(argstr)]);`, `notify(player, "deaf");`)
		verb(id, "numbers", "any", `notify(player, tostr(task_id(), " ", toint(sort(connected_players(1))[1])));`)
		verb(id, "ask", "any", `notify(player, "name?");`, `notify(player, "hello " + read());`)
	}
	path := filepath.Join(dir, "world.db")
	if err := format.WriteCheckpoint(path, s, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".new", path); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(path + ".new.waifids")

	w := &upgradeWorld{t: t, dir: dir}
	var held []net.Listener
	for range 4 {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, l)
		w.addresses = append(w.addresses, l.Addr().String())
	}
	for _, l := range held {
		_ = l.Close()
	}
	w.operator, w.addresses = w.addresses[3], w.addresses[:3]
	w.write("operator", w.operator)
	certificate, key := w.certificate()
	w.listen("tcp://"+w.addresses[0], fmt.Sprintf("tls://%s?cert=%s&key=%s", w.addresses[1], certificate, key))
	return w
}

func (w *upgradeWorld) write(name, text string) string {
	w.t.Helper()
	path := filepath.Join(w.dir, name)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		w.t.Fatal(err)
	}
	return filepath.ToSlash(path)
}

func (w *upgradeWorld) listen(specs ...string) { w.write("listen", strings.Join(specs, "\n")) }

func (w *upgradeWorld) certificate() (certificate, key string) {
	w.t.Helper()
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		w.t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, private.Public(), private)
	if err != nil {
		w.t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		w.t.Fatal(err)
	}
	block := func(kind string, b []byte) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: b}))
	}
	return w.write("cert.pem", block("CERTIFICATE", der)), w.write("key.pem", block("PRIVATE KEY", pkcs8))
}

// output is the file that a process and its successors print to.
type output struct{ *os.File }

func (o output) String() string {
	text, err := os.ReadFile(o.Name())
	if err != nil {
		return err.Error()
	}
	return string(text)
}

type serverProcess struct {
	*upgradeWorld
	cmd    *exec.Cmd
	stdin  io.Closer
	output output
	exited chan struct{}
}

func (w *upgradeWorld) start(env ...string) *serverProcess {
	w.t.Helper()
	executable, err := os.Executable()
	if err != nil {
		w.t.Fatal(err)
	}
	file, err := os.CreateTemp(w.dir, "output")
	if err != nil {
		w.t.Fatal(err)
	}
	p := &serverProcess{upgradeWorld: w, output: output{file}, exited: make(chan struct{})}
	p.cmd = exec.Command(executable, "-test.run=^TestUpgradeServerProcess$", "-test.timeout=2m")
	p.cmd.Env = append(append(os.Environ(), upgradeDirEnv+"="+w.dir), env...)
	p.cmd.Stdout, p.cmd.Stderr = file, file
	// Not StdinPipe: a server under systemd shares it with its successors.
	stdin, keep, err := os.Pipe()
	if err != nil {
		w.t.Fatal(err)
	}
	p.cmd.Stdin, p.stdin = stdin, keep
	err = p.cmd.Start()
	_ = stdin.Close()
	if err != nil {
		w.t.Fatal(err)
	}
	go func() {
		_ = p.cmd.Wait()
		close(p.exited)
	}()
	w.t.Cleanup(func() {
		_ = p.stdin.Close()
		p.wait()
		_ = file.Close()
		if w.t.Failed() {
			w.t.Logf("server process:\n%s", p.output)
		}
	})
	return p
}

// wait returns whether the process ended without an error.
func (p *serverProcess) wait() bool {
	p.t.Helper()
	select {
	case <-p.exited:
	case <-time.After(30 * time.Second):
		_ = p.cmd.Process.Kill()
		p.t.Error("a server process did not end")
		<-p.exited
	}
	return p.cmd.ProcessState.Success()
}

// expect waits until the process has logged text.
func (p *serverProcess) expect(text string) {
	p.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); !strings.Contains(p.output.String(), text); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			p.t.Fatalf("the server did not log %q", text)
		}
	}
}

type player struct {
	t    *testing.T
	conn net.Conn
	r    *bufio.Reader
}

func (w *upgradeWorld) connect(id int, config *tls.Config) *player {
	w.t.Helper()
	p := w.dial(config)
	p.ask(fmt.Sprintf("connect #%d", id), "*** Connected ***")
	return p
}

func (w *upgradeWorld) dial(config *tls.Config) *player {
	w.t.Helper()
	address := w.addresses[0]
	if config != nil {
		address = w.addresses[1]
	}
	var conn net.Conn
	err := errors.New("not tried")
	for deadline := time.Now().Add(10 * time.Second); err != nil; time.Sleep(10 * time.Millisecond) {
		if conn, err = net.Dial("tcp4", address); err != nil && time.Now().After(deadline) {
			w.t.Fatal(err)
		}
	}
	w.t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(time.Minute))
	if config != nil {
		config.InsecureSkipVerify = true
		conn = tls.Client(conn, config)
	}
	return &player{w.t, conn, bufio.NewReader(conn)}
}

func (p *player) ask(line, want string) {
	p.t.Helper()
	if _, err := io.WriteString(p.conn, line+"\r\n"); err != nil {
		p.t.Fatal(err)
	}
	p.expect(want)
}

// numbers returns the number of a new task and of the newest connection that has
// not logged in.
func (p *player) numbers() (task, connection int) {
	p.t.Helper()
	conn, err := net.Dial("tcp4", p.conn.RemoteAddr().String())
	if err != nil {
		p.t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	for deadline := time.Now().Add(5 * time.Second); connection >= 0; {
		if time.Now().After(deadline) {
			p.t.Fatal("the new connection is not listed")
		}
		if _, err := io.WriteString(p.conn, "numbers\r\n"); err != nil {
			p.t.Fatal(err)
		}
		if _, err := fmt.Fscanf(p.r, "%d %d\r\n", &task, &connection); err != nil {
			p.t.Fatal(err)
		}
	}
	return task, -connection
}

func (p *player) expect(want string) {
	p.t.Helper()
	if got, err := p.r.ReadString('\n'); err != nil || got != want+"\r\n" {
		p.t.Fatalf("got %q, %v; want %q", got, err, want)
	}
}

func TestUpgradeByStartingTheServerAgain(t *testing.T) {
	w := newUpgradeWorld(t)
	first := w.start()
	plain, secure := w.connect(2, nil), w.connect(3, new(tls.Config))
	plain.ask("log", "log: started")
	// This client's cipher has a state that cannot be moved.
	old := w.connect(4, &tls.Config{MaxVersion: tls.VersionTLS12, CipherSuites: []uint16{tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA}})
	secure.ask("ask", "name?")
	stranger := w.dial(nil) // has not logged in

	fail := w.write("fail", "")
	if w.start().wait() {
		t.Fatal("the server that was told to fail did not")
	}
	if err := os.Remove(fail); err != nil {
		t.Fatal(err)
	}
	first.expect("this server carries on")
	plain.ask("log", "log: started")
	old.ask("log", "log: started")

	for range 20 { // so that a loaded task does not have the highest number
		plain.ask("log", "log: started")
	}
	task, connection := plain.numbers()
	second := w.start()
	second.expect(`"upgrade: this server runs the world now" connections=3 lost=1`)
	if !first.wait() {
		t.Fatal("the old server failed")
	}
	old.expect("*** Shutting down: the server was upgraded, please connect again ***")
	// No second start, and nobody was lost but the one who had to be.
	plain.ask("log", "log: started lost#4")
	secure.ask("Fred", "hello Fred")
	w.connect(5, new(tls.Config)).ask("log", "log: started lost#4")

	if nextTask, nextConnection := plain.numbers(); nextTask <= task || nextConnection <= connection {
		t.Errorf("numbers of task %d and connection %d were used again: %d, %d", task, connection, nextTask, nextConnection)
	}

	// The operator endpoint comes back at its address.
	var err error
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var ready *http.Response
		if ready, err = http.Get("http://" + w.operator + "/readyz"); err == nil {
			_ = ready.Body.Close()
			if ready.StatusCode == http.StatusOK {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("operator endpoint: %v", err)
		}
	}

	// The next one is started with another listener, and the world has closed one.
	_, port, _ := net.SplitHostPort(w.addresses[1])
	plain.ask("deaf "+port, "deaf")
	listens, err := os.ReadFile(filepath.Join(w.dir, "listen"))
	if err != nil {
		t.Fatal(err)
	}
	w.listen(string(listens), "tcp://"+w.addresses[2])
	third := w.start()
	third.expect(`"upgrade: this server runs the world now" connections=4 lost=0`)
	if !second.wait() {
		t.Fatal("the second server failed")
	}
	if conn, err := net.Dial("tcp4", w.addresses[1]); err == nil {
		_ = conn.Close()
		t.Error("a listener that the world closed is open again")
	}
	w.addresses[0] = w.addresses[2]
	w.connect(4, nil)
	plain.ask("log", "log: started lost#4")
	secure.ask("log", "log: started lost#4")
	stranger.ask("connect #4", "*** Connected ***")
}

func TestServerThatCrashedIsNotUpgraded(t *testing.T) {
	w := newUpgradeWorld(t)
	first := w.start()
	w.connect(2, nil)
	first.expect("listening")
	if err := first.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-first.exited
	w.start()
	w.connect(2, nil).ask("log", "log: started")
}
