package app

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// supervisor stands in for systemd's end of NOTIFY_SOCKET.
type supervisor struct {
	*upgradeWorld
	conn *net.UnixConn
}

func newSupervisor(w *upgradeWorld) *supervisor {
	w.t.Helper()
	conn, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Net: "unixgram", Name: filepath.Join(w.dir, "notify")})
	if err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(time.Minute))
	return &supervisor{w, conn}
}

func (s *supervisor) env() string { return "NOTIFY_SOCKET=" + filepath.Join(s.dir, "notify") }

// receive returns the next message and closes what came with it.
func (s *supervisor) receive() string {
	s.t.Helper()
	text, oob := make([]byte, 200), make([]byte, 200)
	n, oobn, _, _, err := s.conn.ReadMsgUnix(text, oob)
	if err != nil {
		s.t.Fatal(err)
	}
	messages, err := syscall.ParseSocketControlMessage(oob[:oobn])
	if err != nil {
		s.t.Fatal(err)
	}
	for _, message := range messages {
		fds, err := syscall.ParseUnixRights(&message)
		if err != nil {
			s.t.Fatal(err)
		}
		for _, fd := range fds {
			_ = syscall.Close(fd)
		}
	}
	return string(text[:n])
}

func TestUpgradeUnderSystemd(t *testing.T) {
	w := newUpgradeWorld(t)
	systemd := newSupervisor(w)
	first := w.start(systemd.env())
	if got := systemd.receive(); got != "READY=1" {
		t.Fatalf("got %q", got)
	}
	plain := w.connect(2, nil)

	fail := w.write("fail", "")
	failed := w.start()
	if failed.wait() || !strings.Contains(failed.output.String(), "did not load the database") {
		t.Fatal("the failure was not reported")
	}
	plain.ask("log", "log: started")
	if err := os.Remove(fail); err != nil {
		t.Fatal(err)
	}

	asked := w.start()
	var pid int
	if got := systemd.receive(); !strings.HasPrefix(got, "MAINPID=") {
		t.Fatalf("got %q", got)
	} else if _, err := fmt.Sscanf(got, "MAINPID=%d", &pid); err != nil {
		t.Fatal(err)
	}
	// The old server must not go before systemd has understood.
	select {
	case <-first.exited:
		t.Error("the old server did not wait for systemd")
	case <-time.After(200 * time.Millisecond):
	}
	if got := systemd.receive(); got != "BARRIER=1" {
		t.Fatalf("got %q", got)
	}
	if !asked.wait() || !first.wait() {
		t.Fatal("a server failed")
	}
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		t.Fatal(err)
	}
	for _, process := range []*serverProcess{first, asked} {
		if strings.Contains(string(stat), fmt.Sprintf("PPid:\t%d\n", process.cmd.Process.Pid)) {
			t.Error("the new server is another server's child")
		}
	}
	plain.ask("log", "log: started")

	// The new server shares the first one's input, which ends it.
	_ = first.stdin.Close()
	for deadline := time.Now().Add(30 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatal("the new server did not end")
		}
	}
}

func TestUpgradeIsRefusedWhereSystemdWouldStopTheNewServer(t *testing.T) {
	w := newUpgradeWorld(t)
	w.write("systemd", "")
	w.start()
	plain := w.connect(2, nil)
	refused := w.start()
	if refused.wait() || !strings.Contains(refused.output.String(), "NotifyAccess=main") {
		t.Error("the upgrade was not refused")
	}
	plain.ask("log", "log: started")
}
