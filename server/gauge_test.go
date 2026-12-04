package server

import (
	"context"
	"expvar"
	"runtime"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestServerGaugesFollowLatestServerWithoutRetainingIt(t *testing.T) {
	first := serverWithGaugeConnections(2)
	first.publishGauges()
	gauge := expvar.Get("barn.connections_live")
	if got := gauge.String(); got != "2" {
		t.Fatalf("first server connections = %s, want 2", got)
	}

	func() {
		second := serverWithGaugeConnections(1)
		second.publishGauges()
		if got := gauge.String(); got != "1" {
			t.Fatalf("second server connections = %s, want 1", got)
		}
		runtime.KeepAlive(second)
	}()
	runtime.GC()
	if got := gauge.String(); got != "0" {
		t.Fatalf("collected server connections = %s, want 0", got)
	}
	runtime.KeepAlive(first)
}

func serverWithGaugeConnections(count int) *Server {
	manager := NewConnectionManager(0)
	for i := range count {
		manager.playerConns[types.ObjID(i)] = &Connection{ctx: context.Background()}
	}
	return &Server{connManager: manager}
}
