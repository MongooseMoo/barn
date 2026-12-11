package server

import (
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/internal/listener"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
	"golang.org/x/sys/unix"
)

func TestConnectionOptionTransportEffects(t *testing.T) {
	store := dbstore.NewStore()
	player := addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
	runtime := engine.NewRuntime(store)
	t.Cleanup(runtime.Stop)
	manager := NewConnectionManager(0)
	setTestConnectionManager(runtime.Session(), manager)
	accepted := make(chan *Connection, 1)
	manager.setConnectionHandler(func(conn *Connection) { accepted <- conn })
	if err := manager.BindListeners([]listener.Spec{{Protocol: listener.ProtocolTCP, Interface: "127.0.0.1"}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(manager.CloseListeners)
	manager.StartAccepting()
	deadline := time.Now().Add(5 * time.Second)
	client, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(manager.GetListenPort())), time.Until(deadline))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	if err := client.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	var conn *Connection
	select {
	case conn = <-accepted:
	case <-time.After(time.Until(deadline)):
		t.Fatal("loopback connection was not accepted")
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := manager.SwitchPlayer(types.ObjID(-conn.ID), player); err != nil {
		t.Fatal(err)
	}
	ctx := task.NewContext()
	ctx.Player, ctx.Programmer, ctx.IsWizard, ctx.Store = player, player, true, store
	execution := runtime.Session().NewExecution(ctx, nil)
	setOption := func(name string, value types.Value, want types.ErrorCode) {
		t.Helper()
		result, ok := runtime.Session().CallByNameWithExecution("set_connection_option", execution, []types.Value{
			types.NewObj(player), types.NewStr(name), value,
		})
		if !ok || result.IsError() != (want != types.E_NONE) || result.IsError() && result.Error != want {
			t.Fatalf("set %s: got %+v, want %v", name, result, want)
		}
	}
	for _, echo := range []struct {
		value types.Value
		want  string
	}{{types.NewInt(0), "\xff\xfb\x01"}, {types.NewStr("yes"), "\xff\xfc\x01"}} {
		setOption("client-echo", echo.value, types.E_NONE)
		var got [3]byte
		if _, err := io.ReadFull(client, got[:]); err != nil || string(got[:]) != echo.want {
			t.Fatalf("Telnet echo frame = % x, %v; want % x", got, err, echo.want)
		}
	}
	raw, err := conn.transport.(*TCPTransport).conn.(*net.TCPConn).SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	checkSocket := func(level, option, want int) {
		t.Helper()
		var got int
		var socketErr error
		err := raw.Control(func(fd uintptr) { got, socketErr = unix.GetsockoptInt(int(fd), level, option) })
		if err != nil || socketErr != nil || got != want {
			t.Fatalf("socket option %d/%d = %d, errors %v/%v; want %d", level, option, got, err, socketErr, want)
		}
	}
	checkSocket(unix.SOL_SOCKET, unix.SO_KEEPALIVE, 0)
	setOption("keep-alive", types.NewMap([][2]types.Value{
		{types.NewStr("idle"), types.NewInt(30)},
		{types.NewStr("interval"), types.NewInt(6)},
		{types.NewStr("count"), types.NewInt(4)},
	}), types.E_NONE)
	checkSocket(unix.SOL_SOCKET, unix.SO_KEEPALIVE, 1)
	checkSocket(unix.IPPROTO_TCP, unix.TCP_KEEPIDLE, 30)
	checkSocket(unix.IPPROTO_TCP, unix.TCP_KEEPINTVL, 6)
	checkSocket(unix.IPPROTO_TCP, unix.TCP_KEEPCNT, 4)
	setOption("keep-alive", types.NewMap([][2]types.Value{
		{types.NewStr("idle"), types.NewInt(25)},
		{types.NewStr("count"), types.NewInt(128)},
	}), types.E_INVARG)
	checkSocket(unix.IPPROTO_TCP, unix.TCP_KEEPIDLE, 30)
	checkSocket(unix.IPPROTO_TCP, unix.TCP_KEEPCNT, 4)
	setOption("keep-alive", types.NewInt(0), types.E_NONE)
	checkSocket(unix.SOL_SOCKET, unix.SO_KEEPALIVE, 0)
}
