package server

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

// systemd follows one main process of a service and stops the service when that
// exits. So the running server starts its successor itself, inside the service,
// and tells systemd that the successor is the main process now.

const (
	notifySocketEnv  = "NOTIFY_SOCKET"
	upgradeSocketEnv = "BARN_UPGRADE_SOCKET" // the control connection's descriptor
	upgradeDetachEnv = "BARN_UPGRADE_DETACH"
	upgradeSocketFD  = 3 // what exec.Cmd makes of its first extra file
)

func supervised() bool { return os.Getenv(notifySocketEnv) != "" }

// cannotBeReplaced says why the supervisor would not let another process take
// this one's place.
func cannotBeReplaced() string {
	if !supervised() && os.Getenv("SYSTEMD_EXEC_PID") == strconv.Itoa(os.Getpid()) {
		return "systemd would stop the new server: the unit needs NotifyAccess=main"
	}
	return ""
}

// startInside starts p where this process runs, with the same environment, and
// returns a connection to it. p's parent exits at once, so that systemd adopts
// it: systemd does not wait for a main process that is not its child.
func startInside(p program) (*net.UnixConn, error) {
	pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, os.NewSyscallError("socketpair", err)
	}
	ours, theirs := os.NewFile(uintptr(pair[0]), "upgrade"), os.NewFile(uintptr(pair[1]), "upgrade")
	defer func() { _ = ours.Close(); _ = theirs.Close() }()
	conn, err := net.FileConn(ours)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(p.Path, p.Args...)
	cmd.Dir = p.Dir
	cmd.Env = append(os.Environ(), upgradeDetachEnv+"=1", fmt.Sprintf("%s=%d", upgradeSocketEnv, upgradeSocketFD))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.ExtraFiles = []*os.File{theirs}
	if err := cmd.Run(); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("start %s: %w", p.Path, err)
	}
	return conn.(*net.UnixConn), nil
}

// DetachIfAsked starts this program again and exits if startInside started it.
// Call it before anything else.
func DetachIfAsked() {
	if os.Getenv(upgradeDetachEnv) == "" {
		return
	}
	_ = os.Unsetenv(upgradeDetachEnv)
	path, err := os.Executable()
	if err == nil {
		cmd := exec.Command(path, os.Args[1:]...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		cmd.ExtraFiles = []*os.File{os.NewFile(upgradeSocketFD, "upgrade")}
		err = cmd.Start()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "barn: upgrade:", err)
		os.Exit(1)
	}
	os.Exit(0)
}

// inheritedConn returns the connection to the server that started this one with
// startInside, or nil.
func inheritedConn() (*net.UnixConn, error) {
	if os.Getenv(upgradeSocketEnv) == "" {
		return nil, nil
	}
	_ = os.Unsetenv(upgradeSocketEnv) // it means nothing to what exec() runs
	file := os.NewFile(upgradeSocketFD, "upgrade")
	defer func() { _ = file.Close() }()
	conn, err := net.FileConn(file)
	if err != nil {
		return nil, fmt.Errorf("inherited upgrade socket: %w", err)
	}
	unix, ok := conn.(*net.UnixConn)
	if !ok {
		_ = conn.Close()
		return nil, errors.New("inherited upgrade socket: not a Unix socket")
	}
	return unix, nil
}

func dialSupervisor() (*net.UnixConn, error) {
	return net.DialUnix("unixgram", nil, &net.UnixAddr{Net: "unixgram", Name: os.Getenv(notifySocketEnv)})
}

// notifyReady tells the supervisor that the server is up.
func notifyReady() error {
	if !supervised() {
		return nil
	}
	conn, err := dialSupervisor()
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	_, err = io.WriteString(conn, "READY=1")
	return err
}

// notifySuccessor tells the supervisor that pid is the main process now, and
// waits until it knows: after this the caller may exit.
func notifySuccessor(pid int) error {
	if !supervised() {
		return nil
	}
	conn, err := dialSupervisor()
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if _, err := fmt.Fprintf(conn, "MAINPID=%d", pid); err != nil {
		return err
	}
	// systemd closes the descriptor sent with BARRIER=1 when it has dealt with
	// every message before it.
	done, sent, err := os.Pipe()
	if err != nil {
		return err
	}
	defer func() { _ = done.Close() }()
	rights := syscall.UnixRights(int(sent.Fd()))
	raw, err := conn.SyscallConn()
	if err == nil {
		// WriteMsgUnix does not write to a connected datagram socket.
		var sendErr error
		err = raw.Write(func(fd uintptr) bool {
			sendErr = syscall.Sendmsg(int(fd), []byte("BARRIER=1"), rights, nil, 0)
			return !errors.Is(sendErr, syscall.EAGAIN)
		})
		err = errors.Join(err, os.NewSyscallError("sendmsg", sendErr))
	}
	_ = sent.Close()
	if err != nil {
		return err
	}
	_ = done.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := done.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		return fmt.Errorf("systemd did not answer: %w", err)
	}
	return nil
}
