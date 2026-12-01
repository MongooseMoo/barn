package builtins

import (
	"testing"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestPruningKilledHTTPReaderDropsPendingRequest(t *testing.T) {
	const player types.ObjID = 8
	session := ctxWithConnManager(&stubConnManager{conn: &stubConn{id: 8}}).Session
	target := task.NewState(101, player, 1000, 5)
	if value, complete := session.prepareHTTPRead(player, int64(player), "request", target); complete {
		t.Fatalf("first reader finished without input: %v", value)
	}
	if handled, _ := session.HandleHeldInput(player, int64(player), "GET /old~0D~0A", false); !handled {
		t.Fatal("first reader did not accept the partial request")
	}

	target.Kill()
	if session.HasPendingHTTPRead(player) {
		t.Fatal("killed waiter survived the normal read-side prune")
	}
	session.CancelHTTPReadTask(target.ID)

	fresh := task.NewState(102, player, 1000, 5)
	if value, complete := session.prepareHTTPRead(player, int64(player), "request", fresh); complete {
		t.Fatalf("second reader received stale input: %v", value)
	}
	if handled, _ := session.HandleHeldInput(player, int64(player), "GET /fresh~0D~0A~0D~0A", false); !handled {
		t.Fatal("second reader did not accept the fresh request")
	}
	if fresh.GetState() != task.TaskQueued {
		t.Fatal("fresh request did not wake the second reader")
	}
	if got := mustStringAt(t, mustMapValue(t, fresh.WakeValue), "uri"); got != "/fresh" {
		t.Fatalf("second reader URI = %q, want /fresh", got)
	}
}

func TestKillingLaterHTTPReaderPreservesFrontRequest(t *testing.T) {
	for _, pruneFirst := range []bool{false, true} {
		name := "explicit cleanup"
		if pruneFirst {
			name = "read-side prune"
		}
		t.Run(name, func(t *testing.T) {
			const player types.ObjID = 8
			session := ctxWithConnManager(&stubConnManager{conn: &stubConn{id: 8}}).Session
			front := task.NewState(101, player, 1000, 5)
			if value, complete := session.prepareHTTPRead(player, int64(player), "request", front); complete {
				t.Fatalf("front reader finished without input: %v", value)
			}
			if handled, _ := session.HandleHeldInput(player, int64(player), "GET /kept~0D~0A", false); !handled {
				t.Fatal("front reader did not accept the partial request")
			}
			later := task.NewState(102, player, 1000, 5)
			if value, complete := session.prepareHTTPRead(player, int64(player), "request", later); complete {
				t.Fatalf("later reader unexpectedly finished: %v", value)
			}

			later.Kill()
			if pruneFirst && !session.HasPendingHTTPRead(player) {
				t.Fatal("killing the later waiter removed the live front waiter")
			}
			session.CancelHTTPReadTask(later.ID)
			if handled, _ := session.HandleHeldInput(player, int64(player), "Host: local~0D~0A~0D~0A", false); !handled {
				t.Fatal("front reader did not accept the closing headers")
			}
			if front.GetState() != task.TaskQueued {
				t.Fatal("front reader did not finish its request")
			}
			if got := mustStringAt(t, mustMapValue(t, front.WakeValue), "uri"); got != "/kept" {
				t.Fatalf("front reader URI = %q, want /kept", got)
			}
		})
	}
}
