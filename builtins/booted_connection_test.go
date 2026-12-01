package builtins

import (
	"testing"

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
	}
	for _, tc := range cases {
		res := admitTestBuiltin(tc.name, ctx, tc.args)
		if res.Flow != types.FlowException || res.Error != types.E_INVARG {
			t.Errorf("%s on a booted connection = %+v, want E_INVARG", tc.name, res)
		}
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
	ctx.IsWizard = true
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

func TestConnectionNameLookupCommitsBeforeThreadedWork(t *testing.T) {
	ctx, taskValue := threadedCtx()
	manager := &stubConnManager{conn: &stubConn{id: 1}}
	configureTestHost(ctx.Session, func(host *Host) { host.ConnManager = manager })
	args := []types.Value{types.NewObj(7), types.NewInt(1)}

	result := admitTestBuiltin("connection_name_lookup", ctx, args)
	if result.Flow != types.FlowSuspend || len(ctx.PendingEffects) != 1 || manager.nameLookups.Load() != 0 {
		t.Fatalf("lookup before commit = %+v, effects=%d, calls=%d", result, len(ctx.PendingEffects), manager.nameLookups.Load())
	}
	FlushPendingEffects(ctx)
	waitForSQLiteResume(t, taskValue)
	if taskValue.WakeValue.String() != `"lookup"` {
		t.Fatalf("lookup wake value = %v, want lookup", taskValue.WakeValue)
	}
}

func TestConnectionNameLookupInlineRewriteCrossesEffectBoundary(t *testing.T) {
	manager := &stubConnManager{conn: &stubConn{id: 1}}
	ctx := ctxWithConnManager(manager)
	ctx.IsWizard = true
	crossings := 0
	ctx.BeforeIrreversibleEffect = func(name string) bool {
		crossings++
		if name != "connection_name_lookup" {
			t.Errorf("effect name = %q, want connection_name_lookup", name)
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

// Inside a transaction boot_player is a commit-deferred effect, but Toast
// sets disconnect_me at the call: the booting task's own next calls already see
// no connection, and connected_players no longer lists it.
func TestBootingTaskSeesItsPendingBoot(t *testing.T) {
	conn := &stubConn{id: 1, remote: "127.0.0.1:4000"}
	ctx := ctxWithConnManager(&stubConnManager{conn: conn, listen: 7777})
	ctx.IsWizard = true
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
	ctx.IsWizard = true
	for _, id := range []int64{9223372036854775807, -1, 2} {
		res := admitTestBuiltin("boot_player", ctx, []types.Value{types.NewObj(types.ObjID(id))})
		if res.IsError() || res.Val.Type() != types.TYPE_INT || res.Val.Int() != 0 {
			t.Errorf("boot_player(#%d) without a host = %+v, want 0", id, res)
		}
	}
	ctx.IsWizard = false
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
