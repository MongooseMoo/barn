package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	dbformat "github.com/MongooseMoo/barn/db/format"
	"github.com/MongooseMoo/barn/internal/listener"
	"github.com/MongooseMoo/turnover"
)

// A server that is started like a running one takes its place. They meet in a
// directory named by what they have in common: the database, and the interface
// and port of the first listener. In it the running server listens on a Unix
// socket named by the time its process started.

// upgradeVersion changes when two servers could misunderstand each other.
const upgradeVersion = 1

const (
	// upgradeTimeout bounds how long the world stands still. Loading the
	// database takes most of it.
	upgradeTimeout = 2 * time.Minute
	greetTimeout   = 30 * time.Second // the new process may still be starting
)

type (
	helloMessage struct {
		Version, PID int
		Program      program
	}
	welcomeMessage struct {
		Version   int
		Refusal   string
		Delegated bool // the running server starts Program itself; a resultMessage follows
	}
	resultMessage struct{ Error string }

	// program is how a server was started.
	program struct {
		Path, Dir string
		Args      []string
	}
)

var processStart = time.Now()

// ErrUpgraded is what TakeOver returns when the running server has replaced
// itself with a process that it started like this one.
var ErrUpgraded = errors.New("the running server was upgraded")

const (
	startTimeFormat = "%016x"
	socketsName     = "sockets" // where the second connection of an upgrade is made
)

// meetingPlace returns the directory, or "" if this server has no fixed port to
// be known by.
func (s *Server) meetingPlace() string {
	first := s.listenerSpecs[0]
	if first.Port == 0 || runtime.GOOS == "tamago" { // which has no processes
		return ""
	}
	address := first.Interface
	switch {
	case address == "" && first.IPv6:
		address = "::"
	case address == "":
		address = "0.0.0.0"
	}
	return fmt.Sprintf("%s.running.%s-%d", s.dbPath, strings.ReplaceAll(address, ":", "_"), first.Port)
}

func unixAddr(dir, name string) *net.UnixAddr {
	return &net.UnixAddr{Net: "unix", Name: filepath.Join(dir, name)}
}

// announce lets other processes find this server. It has the port, so whatever
// else is in the directory is left over.
func (s *Server) announce() (*net.UnixListener, error) {
	dir := s.meetingPlace()
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	// Who can connect gets the keys of every TLS connection.
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	old, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, entry := range old {
		_ = os.Remove(filepath.Join(dir, entry.Name()))
	}
	return net.ListenUnix("unix", unixAddr(dir, fmt.Sprintf(startTimeFormat, processStart.UnixNano())))
}

// awaitSuccessors passes the processes that want to take over to the main loop,
// which deals with them between checkpoints, until the server stops.
func (s *Server) awaitSuccessors() {
	if s.meetingPlace() == "" {
		return
	}
	announced, err := s.announce()
	if err != nil {
		slog.Warn("this server cannot be upgraded while it runs", slog.Any("err", err))
		return
	}
	context.AfterFunc(s.ctx, func() { _ = announced.Close() })
	s.backgroundWG.Add(1)
	go func() {
		defer s.backgroundWG.Done()
		for {
			conn, err := announced.AcceptUnix()
			if err != nil {
				return
			}
			select {
			case s.successors <- conn:
			case <-s.ctx.Done():
				_ = conn.Close()
				return
			}
		}
	}()
}

// upgradeTo hands everything to the process at the other end of conn and
// reports whether another process runs the world now. If not, this server
// carries on.
func (s *Server) upgradeTo(conn *net.UnixConn) bool {
	slog.Info("upgrade: another process asks to take over")
	start := time.Now()
	if err := s.tryUpgrade(conn, false); err != nil {
		slog.Error("upgrade failed; this server carries on", slog.Any("err", err))
		return false
	}
	slog.Info("upgrade complete; the new process runs the world", slog.Int64("duration_ms", time.Since(start).Milliseconds()))
	return true
}

// tryUpgrade does the work of upgradeTo. inside means that this server started
// the process at the other end.
func (s *Server) tryUpgrade(conn *net.UnixConn, inside bool) error {
	defer func() { _ = conn.Close() }()
	deadline := time.Now().Add(greetTimeout)
	_ = conn.SetDeadline(deadline)
	link := newUpgradeLink(conn, nil)
	var hello helloMessage
	if err := link.dec.Decode(&hello); err != nil {
		if inside && errors.Is(err, io.EOF) {
			return errors.New("the new server stopped before it could take over; the service's log says why")
		}
		return fmt.Errorf("greet the new server: %w", err)
	}
	answer := welcomeMessage{Version: upgradeVersion, Refusal: cannotBeReplaced(), Delegated: supervised() && !inside}
	if hello.Version != upgradeVersion {
		answer.Refusal = fmt.Sprintf("it speaks upgrade version %d and the new one %d", upgradeVersion, hello.Version)
	}
	if answer.Refusal != "" {
		_ = link.enc.Encode(answer)
		return errors.New(answer.Refusal)
	}
	if answer.Delegated {
		if err := link.enc.Encode(answer); err != nil {
			return fmt.Errorf("greet the new server: %w", err)
		}
		successor, err := startInside(hello.Program)
		if err == nil {
			err = s.tryUpgrade(successor, true)
		}
		var result resultMessage
		if err != nil {
			result.Error = err.Error()
		}
		_ = conn.SetDeadline(time.Now().Add(greetTimeout))
		_ = link.enc.Encode(result) // nobody else needs to know
		return err
	}
	// Only the process that is answered here gets to know that this is open.
	address := unixAddr(s.meetingPlace(), socketsName)
	_ = os.Remove(address.Name)
	listener, err := net.ListenUnix("unix", address)
	if err != nil {
		return err
	}
	defer func() { _ = listener.Close() }()
	if err := link.enc.Encode(answer); err != nil {
		return fmt.Errorf("greet the new server: %w", err)
	}
	_ = listener.SetDeadline(deadline)
	sockets, err := listener.AcceptUnix()
	if err != nil {
		return fmt.Errorf("greet the new server: %w", err)
	}
	_ = conn.SetDeadline(time.Time{})
	link.sockets = turnover.NewLink(sockets)
	ctx, cancel := context.WithTimeout(s.ctx, upgradeTimeout)
	defer cancel()
	if err := s.giveWay(ctx, link); err != nil {
		return err
	}
	if err := notifySuccessor(hello.PID); err != nil {
		slog.Error("upgrade: the supervisor may stop the new server", slog.Any("err", err))
	}
	return nil
}

// stopAfterUpgrade ends a server whose world another process runs. No hooks run
// and nothing is saved.
func (s *Server) stopAfterUpgrade() {
	s.cancel()
	s.stopInput("the server was upgraded, please connect again", true) // whoever could not move
	s.finishShutdown()
	if s.lifecycle != nil {
		s.lifecycle.Stopped()
	}
}

// TakeOver looks for a running server that was started like this one. If there
// is one, it stands still when TakeOver returns true, and LoadDatabase and Start
// put this server in its place. If they fail it carries on.
//
// Under systemd the running server does it with a process of its own, and there
// is nothing left to do: see ErrUpgraded.
//
// Call it before ReserveListeners.
func (s *Server) TakeOver() (bool, error) {
	conn, err := inheritedConn()
	if err != nil {
		return false, err
	}
	if conn == nil {
		conn = s.dialRunning()
	}
	if conn == nil {
		return false, nil
	}
	slog.Info("upgrade: taking over from the running server")
	if err := s.meet(conn); err != nil {
		_ = conn.Close()
		if errors.Is(err, ErrUpgraded) {
			return false, err
		}
		return false, fmt.Errorf("take over from the running server: %w", err)
	}
	return true, nil
}

func (s *Server) meet(conn *net.UnixConn) error {
	link := newUpgradeLink(conn, nil)
	_ = conn.SetDeadline(time.Now().Add(upgradeTimeout)) // it may be in the middle of a checkpoint
	path, err := os.Executable()
	if err != nil {
		return err
	}
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	if err := link.enc.Encode(helloMessage{upgradeVersion, os.Getpid(), program{path, dir, os.Args[1:]}}); err != nil {
		return err
	}
	var welcome welcomeMessage
	if err := link.dec.Decode(&welcome); err != nil {
		return err
	}
	if welcome.Refusal != "" {
		return errors.New(welcome.Refusal)
	}
	if welcome.Delegated {
		_ = conn.SetDeadline(time.Now().Add(greetTimeout + upgradeTimeout))
		var result resultMessage
		if err := link.dec.Decode(&result); err != nil {
			return err
		}
		if result.Error != "" {
			return errors.New(result.Error)
		}
		return ErrUpgraded
	}
	sockets, err := net.DialUnix("unix", nil, unixAddr(s.meetingPlace(), socketsName))
	if err != nil {
		return err
	}
	link.sockets = turnover.NewLink(sockets)
	_ = conn.SetDeadline(time.Time{})
	if err := s.receiveWorld(link); err != nil {
		link.close()
		return err
	}
	s.predecessor = link
	s.ordinaryDumpStarted.Store(true)
	return nil
}

// dialRunning connects to the running server that started last, or returns nil.
// If one runs and cannot be reached, this server will fail to get its port.
func (s *Server) dialRunning() *net.UnixConn {
	dir := s.meetingPlace()
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir) // in order of name, so of start time
	if err != nil {
		return nil
	}
	for _, entry := range slices.Backward(entries) {
		if entry.Name() == socketsName {
			continue
		}
		if conn, err := net.DialUnix("unix", nil, unixAddr(dir, entry.Name())); err == nil {
			return conn
		}
	}
	return nil
}

// DatabaseFile is the file that LoadDatabase reads. In an upgrade that is what
// the running server has just saved.
func (s *Server) DatabaseFile() string {
	if s.predecessor != nil {
		return s.dbPath + ".new"
	}
	return s.dbPath
}

// ownListeners returns the listeners to bind at startup. In an upgrade that is
// what the running server was not started with: the others arrive, unless the
// world has closed them.
func (s *Server) ownListeners() []listener.Spec {
	if s.predecessor == nil {
		return s.listenerSpecs
	}
	return slices.DeleteFunc(slices.Clone(s.listenerSpecs), func(spec listener.Spec) bool {
		return slices.ContainsFunc(s.arriving.Startup, func(old listener.Spec) bool {
			return spec.Protocol == old.Protocol && spec.Interface == old.Interface && spec.IPv6 == old.IPv6 &&
				spec.Port == old.Port && spec.Path == old.Path
		})
	})
}

// takePlace gets the listeners and connections of the running server, which
// stops. Then it tells the world who did not arrive. Call start once input is
// processed.
func (s *Server) takePlace() (start func(), err error) {
	ctx, cancel := context.WithTimeout(s.ctx, upgradeTimeout)
	defer cancel()
	start, err = s.receiveSockets(ctx, s.predecessor)
	if err != nil {
		return nil, err
	}
	lost := s.dropLost()
	slog.Info("upgrade: this server runs the world now",
		slog.Int("connections", len(s.connManager.connectionsByID())), slog.Int("lost", lost))
	return start, nil
}

// dropLost tells the world which connections did not arrive and returns how many.
func (s *Server) dropLost() int {
	s.checkpointedConns = slices.DeleteFunc(s.checkpointedConns, func(saved dbformat.ActiveConnection) bool {
		return s.connManager.GetConnection(saved.Player) != nil
	})
	lost := s.checkpointedConns
	s.callCheckpointedConnectionHooks()
	for _, saved := range lost {
		s.runtime.WakeReadersFor(saved.Player)
	}
	return len(lost)
}
