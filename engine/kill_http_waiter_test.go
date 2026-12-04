package engine

import (
	"testing"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestRuntimeKillDropsPendingHTTPReadBytes(t *testing.T) {
	const player types.ObjID = 5
	const connectionID int64 = 7
	rt := newTestRuntimeWithBuiltins(t, newBoundaryTestStore(t))
	defer rt.Stop()
	configureTestHost(rt.Session(), func(host *builtins.Host) {
		host.ConnManager = &evalCommandStubConnManager{player: player, conn: &evalCommandStubConn{id: connectionID}}
	})
	code := `return read_http("request", #5)["uri"];`
	target := suspendRowTarget(t, rt, 6100, player, code)
	if handled, _ := rt.Session().HandleHeldInput(player, connectionID, "GET /old HTTP/1.1~0D~0A", false); !handled {
		t.Fatal("first reader did not accept the incomplete request")
	}
	if err := rt.KillTask(target.ID, player); err != nil {
		t.Fatal(err)
	}
	fresh := suspendRowTarget(t, rt, 6101, player, code)
	if handled, _ := rt.Session().HandleHeldInput(player, connectionID, "GET /fresh HTTP/1.1~0D~0A~0D~0A", false); !handled {
		t.Fatal("second reader did not accept the fresh request")
	}
	rt.ProcessReadyTasks()
	if state := fresh.GetState(); state != task.TaskCompleted {
		t.Fatalf("second reader state = %v, want completed", state)
	}
	if got := resultString(fresh); got != `"/fresh"` {
		t.Fatalf("second reader result = %s, want /fresh", got)
	}
}
