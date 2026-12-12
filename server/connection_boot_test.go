package server

import (
	"slices"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/types"
)

func bootTestConnection(t *testing.T, cm *ConnectionManager, player types.ObjID) *Connection {
	t.Helper()
	conn := cm.NewConnectionFromTransport(stubTransport{})
	conn.SetPlayer(player)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func TestConnectedSecondsUsesActiveLoginClock(t *testing.T) {
	cm := NewConnectionManager(7777)
	conn := cm.NewConnectionFromTransport(stubTransport{})
	t.Cleanup(func() { _ = conn.Close() })
	if got := conn.ConnectedSeconds(); got >= 0 {
		t.Fatalf("pre-login age = %d, want unavailable", got)
	}
	started := time.Now()
	if err := cm.SwitchPlayer(types.ObjID(-conn.ID), 8); err != nil {
		t.Fatal(err)
	}
	if got := conn.ConnectedSeconds(); got < 0 || got > int64(time.Since(started)/time.Second) {
		t.Fatalf("new login age = %d, want age measured from login", got)
	}
	conn.mu.Lock()
	conn.loginTime = time.Now().Add(-time.Hour)
	conn.mu.Unlock()
	if got := conn.ConnectedSeconds(); got < 3600 {
		t.Fatalf("aged login = %d seconds, want at least an hour", got)
	}
	started = time.Now()
	if err := cm.SwitchPlayer(8, 9); err != nil {
		t.Fatal(err)
	}
	if got := conn.ConnectedSeconds(); got < 0 || got > int64(time.Since(started)/time.Second) {
		t.Fatalf("switched login age = %d, want age measured from the switch", got)
	}
	if err := cm.BootPlayer(9); err != nil {
		t.Fatal(err)
	}
	if got := conn.ConnectedSeconds(); got >= 0 {
		t.Fatalf("booted connection age = %d, want unavailable", got)
	}
}

// A task that boots a player and then yields must not see the player as
// connected. The disconnect event that removes the connection is processed
// later, so the listing itself has to leave a closed connection out
// (audit_set_player_flag_false_boots_active_player).
func TestBootedPlayerIsNotListedAsConnected(t *testing.T) {
	cm := NewConnectionManager(7777)
	conn := bootTestConnection(t, cm, 8)
	cm.playerConns[8] = conn
	if !slices.Contains(cm.ConnectedPlayers(true), 8) {
		t.Fatal("connected player is not listed")
	}
	if err := cm.BootPlayer(8); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(cm.ConnectedPlayers(true), 8) {
		t.Fatal("booted player is still listed before its disconnect event is processed")
	}
}

func TestBootPlayerSucceedsAfterConnectionRemoval(t *testing.T) {
	cm := NewConnectionManager(7777)
	conn := bootTestConnection(t, cm, 8)
	cm.playerConns[8] = conn
	if cm.GetConnection(8) == nil {
		t.Fatal("initial lookup did not find the connection")
	}
	delete(cm.playerConns, 8)
	if err := cm.BootPlayer(8); err != nil {
		t.Fatalf("boot after connection removal: %v", err)
	}
}
