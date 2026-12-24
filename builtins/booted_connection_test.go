package builtins

import (
	"context"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/types"
)

// A booted connection is closed at once (its lifetime channel is closed) but
// stays in the connection manager until its disconnect event is processed.
// Toast's boot_player sets disconnect_me, and connection_info,
// connected_seconds, idle_seconds, connection_name, connection_name_lookup,
// set_connection_option and connection_options all treat
// `!h || h->disconnect_me` as no connection (server.cc bf_connection_info and
// friends), so each raises E_INVARG at once.
func TestConnectionQueriesTreatBootedConnectionAsGone(t *testing.T) {
	ctx, target := bootedConnectionContext()
	cases := []struct {
		name string
		args []types.Value
	}{
		{"connection_info", []types.Value{target}},
		{"connected_seconds", []types.Value{target}},
		{"idle_seconds", []types.Value{target}},
		{"connection_name", []types.Value{target}},
		{"connection_name_lookup", []types.Value{target}},
		{"set_connection_option", []types.Value{target, types.NewStr("binary"), types.NewInt(1)}},
		{"connection_options", []types.Value{target}},
		{"connection_option", []types.Value{target, types.NewStr("binary")}},
	}
	for _, tc := range cases {
		res := admitTestBuiltin(tc.name, ctx, tc.args)
		if res.Flow != types.FlowException || res.Error != types.E_INVARG {
			t.Errorf("%s on a booted connection = %+v, want E_INVARG", tc.name, res)
		}
	}
}

func TestConnectionQueryPermissionOrderWithoutConnection(t *testing.T) {
	target := types.NewObj(7)
	option := types.NewStr("binary")
	tests := []struct {
		name string
		args []types.Value
		want types.ErrorCode
	}{
		{"connection_name", []types.Value{target}, types.E_PERM},
		{"connection_name_lookup", []types.Value{target}, types.E_PERM},
		{"connection_info", []types.Value{target}, types.E_INVARG},
		{"connection_options", []types.Value{target}, types.E_INVARG},
		{"connection_options", []types.Value{target, option}, types.E_INVARG},
		{"connection_option", []types.Value{target, option}, types.E_INVARG},
		{"buffered_output_length", []types.Value{target}, types.E_INVARG},
	}
	hosts := []struct {
		name    string
		manager ConnectionManager
	}{
		{name: "no connection manager"},
		{name: "disconnected", manager: &stubConnManager{}},
	}
	for _, host := range hosts {
		t.Run(host.name, func(t *testing.T) {
			ctx := ctxWithConnManager(host.manager)
			ctx.Player = target.ID()
			ctx.Programmer = 8
			for _, test := range tests {
				if got := admitTestBuiltin(test.name, ctx, test.args); !got.IsError() || got.Error != test.want {
					t.Errorf("%s = %+v, want %s", test.name, got, test.want)
				}
			}
		})
	}
}

func bootedConnectionContext() (*Execution, types.Value) {
	done := make(chan struct{})
	close(done)
	conn := &lifetimeOptionConn{
		stubConn: stubConn{id: 1, remote: "127.0.0.1:4000", listenerPort: 7777, listenerPortSet: true},
		done:     done,
	}
	ctx := ctxWithConnManager(&stubConnManager{conn: conn, listen: 7777})
	setProgrammerWizard(ctx.Context, true)
	return ctx, types.NewObj(-1)
}

// Toast bf_notify sends nothing to a disconnect_me handle and returns 1, so a
// line that would be invalid in binary mode still returns 1.
func TestNotifyToBootedConnectionReturnsOne(t *testing.T) {
	ctx, target := bootedConnectionContext()
	ctx.Session.setConnectionOption(1, nil, "binary", types.NewInt(1))
	res := admitTestBuiltin("notify", ctx, []types.Value{target, types.NewStr("~zz")})
	if res.IsError() || res.Val.Type() != types.TYPE_INT || res.Val.Int() != 1 {
		t.Fatalf("notify on a booted connection = %+v, want 1", res)
	}
}

// Toast bf_name_lookup checks permission before it looks the connection up.
func TestConnectionNameLookupChecksPermissionFirst(t *testing.T) {
	ctx := ctxWithConnManager(&stubConnManager{})
	ctx.Programmer = 5
	res := admitTestBuiltin("connection_name_lookup", ctx, []types.Value{types.NewObj(7)})
	if res.Flow != types.FlowException || res.Error != types.E_PERM {
		t.Fatalf("connection_name_lookup by a non-wizard on another player = %+v, want E_PERM", res)
	}
}

func TestConnectionNameLookupRewriteCrossesEffectBoundary(t *testing.T) {
	manager := &stubConnManager{conn: &stubConn{id: 1}}
	ctx := ctxWithConnManager(manager)
	setProgrammerWizard(ctx.Context, true)
	crossings := 0
	ctx.BeforeIrreversibleEffect = func(name string) bool {
		crossings++
		if name != "connection_name_lookup" {
			t.Errorf("effect name = %q, want connection_name_lookup", name)
		}
		if manager.nameLookups != 1 {
			t.Errorf("lookup calls before crossing = %d, want only the earlier non-rewriting lookup", manager.nameLookups)
		}
		return false
	}
	result := admitTestBuiltin("connection_name_lookup", ctx, []types.Value{types.NewObj(7)})
	if !result.IsNormal() || crossings != 0 {
		t.Fatalf("lookup without rewrite = %+v, crossings = %d", result, crossings)
	}
	result = admitTestBuiltin("connection_name_lookup", ctx, []types.Value{types.NewObj(7), types.NewInt(1)})
	if !result.IsNormal() || crossings != 1 || !ctx.IrreversibleSideEffect {
		t.Fatalf("lookup with rewrite = %+v, crossings = %d, irreversible = %v", result, crossings, ctx.IrreversibleSideEffect)
	}
}

func TestConnectionNameLookupSkipsRewriteOnRetry(t *testing.T) {
	manager := &stubConnManager{conn: &stubConn{id: 1}}
	ctx := ctxWithConnManager(manager)
	setProgrammerWizard(ctx.Context, true)
	ctx.BeforeIrreversibleEffect = func(string) bool { return true }
	result := admitTestBuiltin("connection_name_lookup", ctx, []types.Value{types.NewObj(7), types.NewInt(1)})
	if result.Flow != types.FlowAbortAttempt || manager.nameLookups != 0 {
		t.Fatalf("lookup after retry requested = %+v, calls = %d", result, manager.nameLookups)
	}
}

// Toast bf_name_lookup always runs the lookup through background_thread()
// (server.cc), so a slow resolver suspends only the calling task. A threaded
// connection_name_lookup must not take the exclusive commit gate or run the
// resolver inside the slice: it suspends, starts the lookup once the slice
// commits, and resumes the task with the name (issue #1922).
func TestThreadedConnectionNameLookupRunsOffTheCommitGate(t *testing.T) {
	for _, rewrite := range []int64{0, 1} {
		ctx, taskValue := threadedCtx()
		crossings := 0
		ctx.BeforeIrreversibleEffect = func(string) bool {
			crossings++
			return false
		}
		started := make(chan struct{})
		release := make(chan struct{})
		manager := &stubConnManager{conn: &stubConn{id: 1}, lookup: func(context.Context) (string, error) {
			close(started)
			<-release
			return "resolved.example", nil
		}}
		configureTestHost(ctx.Session, func(host *Host) { host.ConnManager = manager })

		done := make(chan types.Result, 1)
		go func() {
			done <- admitTestBuiltin("connection_name_lookup", ctx, []types.Value{types.NewObj(7), types.NewInt(rewrite)})
		}()
		var result types.Result
		select {
		case result = <-done:
		case <-time.After(time.Second):
			close(release)
			t.Fatalf("rewrite %d: connection_name_lookup ran the resolver inside the slice (gate crossings = %d)", rewrite, crossings)
		}
		if result.Flow != types.FlowSuspend || crossings != 0 || ctx.IrreversibleSideEffect {
			t.Fatalf("rewrite %d: result = %+v, crossings = %d, irreversible = %v; want a suspension off the gate",
				rewrite, result, crossings, ctx.IrreversibleSideEffect)
		}
		select {
		case <-started:
			t.Fatalf("rewrite %d: lookup started before the slice committed", rewrite)
		default:
		}
		FlushPendingEffects(ctx)
		<-started
		close(release)
		waitForSQLiteResume(t, taskValue)
		if got := taskValue.WakeValue; got.Type() != types.TYPE_STR || got.Str() != "resolved.example" {
			t.Fatalf("rewrite %d: wake value = %v, want \"resolved.example\"", rewrite, got)
		}
	}
}

// Toast's name-lookup callback discards its result once the server is
// shutting down; Barn's lookup runs under the runtime context, so shutdown
// cancels a resolver that has not answered.
func TestThreadedConnectionNameLookupCancelledByShutdown(t *testing.T) {
	ctx, taskValue := threadedCtx()
	t.Cleanup(taskValue.Kill)
	runContext, shutdown := context.WithCancel(context.Background())
	t.Cleanup(shutdown)
	cancelled := make(chan struct{})
	manager := &stubConnManager{conn: &stubConn{id: 1}, lookup: func(lookupCtx context.Context) (string, error) {
		<-lookupCtx.Done()
		close(cancelled)
		return "", lookupCtx.Err()
	}}
	configureTestHost(ctx.Session, func(host *Host) {
		host.ConnManager = manager
		host.RuntimeContext = runContext
	})
	if result := admitTestBuiltin("connection_name_lookup", ctx, []types.Value{types.NewObj(7), types.NewInt(1)}); result.Flow != types.FlowSuspend {
		t.Fatalf("connection_name_lookup = %+v, want suspension", result)
	}
	FlushPendingEffects(ctx)
	shutdown()
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("runtime shutdown did not cancel the name lookup")
	}
}

// Inside a transaction boot_player is a commit-deferred effect, but Toast
// sets disconnect_me at the call: the booting task's own next calls already see
// no connection, and connected_players no longer lists it.
func TestBootingTaskSeesItsPendingBoot(t *testing.T) {
	conn := &stubConn{id: 1, remote: "127.0.0.1:4000"}
	ctx := ctxWithConnManager(&stubConnManager{conn: conn, listen: 7777})
	setProgrammerWizard(ctx.Context, true)
	ctx.StoreTxn = ctx.Store.BeginSnapshot(0)
	t.Cleanup(ctx.StoreTxn.Release)
	target := types.NewObj(7)
	if res := admitTestBuiltin("boot_player", ctx, []types.Value{target}); res.IsError() {
		t.Fatalf("boot_player = %+v", res)
	}
	if len(ctx.PendingEffects) != 1 {
		t.Fatalf("boot_player queued %d effects, want 1 deferred boot", len(ctx.PendingEffects))
	}
	if res := admitTestBuiltin("connection_info", ctx, []types.Value{target}); res.Flow != types.FlowException || res.Error != types.E_INVARG {
		t.Errorf("connection_info after boot_player in the same task = %+v, want E_INVARG", res)
	}
	res := admitTestBuiltin("connected_players", ctx, nil)
	if res.IsError() || res.Val.Len() != 0 {
		t.Errorf("connected_players after boot_player in the same task = %+v, want {}", res)
	}
}

// With no host there is no connection to boot: Toast's boot_player() returns
// 0 in emergency mode for any object, valid or not (issue #1154), and still
// raises E_PERM when a non-wizard names another player.
func TestBootPlayerWithoutHostReturnsZero(t *testing.T) {
	ctx := newTestExecution()
	setProgrammerWizard(ctx.Context, true)
	for _, id := range []int64{9223372036854775807, -1, 2} {
		res := admitTestBuiltin("boot_player", ctx, []types.Value{types.NewObj(types.ObjID(id))})
		if res.IsError() || res.Val.Type() != types.TYPE_INT || res.Val.Int() != 0 {
			t.Errorf("boot_player(#%d) without a host = %+v, want 0", id, res)
		}
	}
	ctx.Programmer = 5
	if res := admitTestBuiltin("boot_player", ctx, []types.Value{types.NewObj(6)}); res.Flow != types.FlowException || res.Error != types.E_PERM {
		t.Errorf("non-wizard boot_player(#6) without a host = %+v, want E_PERM", res)
	}
}

// With no host there are no connections: Toast's connected_players() answers
// {} in emergency mode for any argument (issue #1150), not E_INVARG.
func TestConnectedPlayersWithoutHostIsEmpty(t *testing.T) {
	ctx := newTestExecution()
	for _, args := range [][]types.Value{nil, {types.NewInt(-1)}, {types.NewInt(1)}} {
		res := admitTestBuiltin("connected_players", ctx, args)
		if res.IsError() || res.Val.Type() != types.TYPE_LIST || res.Val.Len() != 0 {
			t.Errorf("connected_players(%v) without a host = %+v, want {}", args, res)
		}
	}
}
