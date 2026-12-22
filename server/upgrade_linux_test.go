package server

import (
	"net"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/types"
	"github.com/MongooseMoo/turnover"
)

// Package net turns keepalive on for every socket it gets from another process.
func TestUpgradeKeepsTheKeepAliveSetting(t *testing.T) {
	u := startUpgradeServer(t)
	defer stopServer(t, u.Server)
	quiet, chosen := u.login(t, "tcp", 2), u.login(t, "tls1.3", 3)
	option := types.NewMap([][2]types.Value{{types.NewStr("enabled"), types.NewInt(1)}, {types.NewStr("idle"), types.NewInt(77)}, {types.NewStr("interval"), types.NewInt(11)}, {types.NewStr("count"), types.NewInt(4)}})
	conn := u.connManager.GetConnection(3).(*Connection)
	u.runtime.Session().RestoreConnectionOptions(conn.ID, map[string]types.Value{"keep-alive": option})
	if err := conn.SetKeepAliveConfig(builtins.KeepAliveConfig(option)); err != nil {
		t.Fatal(err)
	}

	pair := func() (net.Conn, net.Conn) {
		l, err := net.Listen("unix", filepath.Join(u.dir, "s"))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = l.Close() }()
		a := dialUnix(t, u.dir)
		b, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		return a, b
	}
	oldControl, newControl := pair()
	oldSockets, newSockets := pair()
	given := make(chan error, 1)
	go func() {
		given <- u.giveWay(t.Context(), newUpgradeLink(oldControl, turnover.NewLink(oldSockets.(*net.UnixConn))))
	}()
	link := newUpgradeLink(newControl, turnover.NewLink(newSockets.(*net.UnixConn)))
	next, err := NewServer(filepath.Join(u.dir, "world.db.new"), u.listenerSpecs, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := next.receiveWorld(link); err != nil {
		t.Fatal(err)
	}
	if err := next.LoadDatabase(); err != nil {
		t.Fatal(err)
	}
	next.runtime.ReleaseStartupFinalization()
	start, _, err := next.receiveSockets(t.Context(), link)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-given; err != nil {
		t.Fatal(err)
	}
	next.input.Start()
	start()
	next.connManager.StartAccepting()
	defer stopServer(t, next)
	u.login(t, "tcp", 4)

	for player, want := range map[types.ObjID][2]int{2: {0, -1}, 3: {1, 77}, 4: {0, -1}} {
		socket := next.connManager.GetConnection(player).(*Connection).transport.(*TCPTransport).conn
		if encrypted, ok := socket.(*turnover.Conn); ok {
			socket = encrypted.NetConn()
		}
		raw, err := socket.(syscall.Conn).SyscallConn()
		if err != nil {
			t.Fatal(err)
		}
		var on, idle int
		if err := raw.Control(func(fd uintptr) {
			on, _ = syscall.GetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_KEEPALIVE)
			idle, _ = syscall.GetsockoptInt(int(fd), syscall.IPPROTO_TCP, syscall.TCP_KEEPIDLE)
		}); err != nil {
			t.Fatal(err)
		}
		if on != want[0] || want[1] >= 0 && idle != want[1] {
			t.Errorf("player %d: keepalive %d, idle %d; want %v", player, on, idle, want)
		}
	}
	for _, c := range []*lineClient{quiet, chosen} {
		if err := c.send("echo ok"); err != nil {
			t.Fatal(err)
		}
		c.expect(t, "ok")
	}
}
