package builtins

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

type closableConn struct {
	*stubConn
	done chan struct{}
}

func (c *closableConn) Done() <-chan struct{} { return c.done }

type bootingConnManager struct {
	*stubConnManager
	conn *closableConn
}

func (m *bootingConnManager) GetConnection(types.ObjID) Connection { return m.conn }
func (m *bootingConnManager) BootPlayer(types.ObjID) error {
	close(m.conn.done)
	return nil
}

// A connection stays registered from boot_player() until its disconnect event
// is processed. Toast closes it between two tasks (server.cc main_loop), so the
// task that boots it reads 0 for no input and every later task gets E_INVARG
// (conformance server/connection_input_queue.yaml).
func TestReadSeesAClosedConnection(t *testing.T) {
	conn := &closableConn{stubConn: &stubConn{id: 1}, done: make(chan struct{})}
	ctx := ctxWithConnManager(&bootingConnManager{stubConnManager: &stubConnManager{}, conn: conn})
	setProgrammerWizard(ctx.Context, true)
	ctx.StoreTxn = ctx.Store.BeginSnapshot(0)
	t.Cleanup(ctx.StoreTxn.Release)
	player := types.NewObj(7)
	read := []types.Value{player, types.NewInt(1)}

	if res := admitTestBuiltin("boot_player", ctx, []types.Value{player}); res.IsError() {
		t.Fatalf("boot_player = %+v", res)
	}
	for range 2 {
		if res := admitTestBuiltin("read", ctx, read); res.IsError() || !res.Val.Equal(types.NewInt(0)) {
			t.Fatalf("read by the task that booted the player = %+v, want 0", res)
		}
	}
	if res := admitTestBuiltin("connection_info", ctx, read[:1]); res.Error != types.E_INVARG {
		t.Errorf("connection_info after the boot and a read = %+v, want E_INVARG", res)
	}
	FlushPendingEffects(ctx)
	if res := admitTestBuiltin("read", ctx, read); res.Flow != types.FlowException || res.Error != types.E_INVARG {
		t.Errorf("read by a later task = %+v, want E_INVARG", res)
	}
}
