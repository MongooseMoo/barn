package builtins

import (
	"slices"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestSetPlayerFlagStagesThroughTransaction(t *testing.T) {
	store := dbstore.NewStore()
	if err := store.Add(dbstore.NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	obj, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject failed: %v", errCode)
	}

	ctx := newTestExecution()
	ctx.Store = store
	ctx.StoreTxn = store.BeginSnapshot(0)
	ctx.IsWizard = true
	if errCode := ctx.StoreTxn.AdoptLiveObject(obj); errCode != types.E_NONE {
		t.Fatalf("AdoptLiveObject failed: %v", errCode)
	}

	res := admitTestBuiltin("set_player_flag", ctx, []types.Value{types.NewObj(obj), types.NewInt(1)})
	if res.IsError() {
		t.Fatalf("set_player_flag failed: %v", res.Error)
	}

	liveFlag, errCode := store.DirectTxn().HasObjectFlag(obj, dbstore.FlagUser)
	if errCode != types.E_NONE {
		t.Fatalf("live HasObjectFlag failed: %v", errCode)
	}
	if liveFlag {
		t.Fatalf("live player flag before commit = true, want false")
	}
	txFlag, errCode := ctx.StoreTxn.HasObjectFlag(obj, dbstore.FlagUser)
	if errCode != types.E_NONE {
		t.Fatalf("tx HasObjectFlag failed: %v", errCode)
	}
	if !txFlag {
		t.Fatalf("tx player flag = false, want true")
	}
	requirePlayers(t, ctx, obj)

	if errCode := ctx.StoreTxn.Commit(); errCode != types.E_NONE {
		t.Fatalf("Commit failed: %v", errCode)
	}
	liveFlag, errCode = store.DirectTxn().HasObjectFlag(obj, dbstore.FlagUser)
	if errCode != types.E_NONE {
		t.Fatalf("live HasObjectFlag after commit failed: %v", errCode)
	}
	if !liveFlag {
		t.Fatalf("live player flag after commit = false, want true")
	}
}

func TestSetPlayerFlagClearDefersBootThroughTransaction(t *testing.T) {
	manager := &stubConnManager{conn: &stubConn{id: 7}}

	store := dbstore.NewStore()
	if err := store.Add(dbstore.NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	obj, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject failed: %v", errCode)
	}
	if errCode := store.DirectTxn().SetObjectFlag(obj, dbstore.FlagUser, true); errCode != types.E_NONE {
		t.Fatalf("SetObjectFlag failed: %v", errCode)
	}

	ctx := ctxWithConnManager(manager)
	ctx.Store = store
	ctx.StoreTxn = store.BeginSnapshot(0)
	ctx.IsWizard = true

	res := admitTestBuiltin("set_player_flag", ctx, []types.Value{types.NewObj(obj), types.NewInt(0)})
	if res.IsError() {
		t.Fatalf("set_player_flag failed: %v", res.Error)
	}
	requirePlayers(t, ctx)
	if len(manager.boots) != 0 {
		t.Fatalf("boots before flush = %#v, want none", manager.boots)
	}
	if len(ctx.PendingEffects) != 1 || ctx.PendingEffects[0].Kind != task.PendingEffectBootPlayer || ctx.PendingEffects[0].BootPlayer != obj {
		t.Fatalf("pending effects = %#v, want boot of %d", ctx.PendingEffects, obj)
	}

	if errCode := ctx.StoreTxn.Commit(); errCode != types.E_NONE {
		t.Fatalf("Commit failed: %v", errCode)
	}
	FlushPendingEffects(ctx)
	if len(manager.boots) != 1 || manager.boots[0] != obj {
		t.Fatalf("boots after flush = %#v, want [%d]", manager.boots, obj)
	}
}

func requirePlayers(t *testing.T, ctx *Execution, want ...types.ObjID) {
	t.Helper()
	res := admitTestBuiltin("players", ctx, nil)
	if res.IsError() || res.Val.Type() != types.TYPE_LIST {
		t.Fatalf("players() = %+v, want %v", res, want)
	}
	var got []types.ObjID
	for _, player := range res.Val.Elements() {
		got = append(got, player.Obj())
	}
	if !slices.Equal(got, want) {
		t.Fatalf("players() = %v, want %v", got, want)
	}
}

func TestPlayersSnapshotRejectsConcurrentMembershipChange(t *testing.T) {
	for _, change := range []string{"promote", "clear", "create", "recycle", "renumber"} {
		t.Run(change, func(t *testing.T) {
			store := dbstore.NewStore()
			for _, id := range []types.ObjID{0, 2} {
				if err := store.Add(dbstore.NewObject(id, 0)); err != nil {
					t.Fatal(err)
				}
			}
			const obj types.ObjID = 2
			direct := store.DirectTxn()
			var want []types.ObjID
			switch change {
			case "clear", "recycle", "renumber":
				if ec := direct.SetObjectFlag(obj, dbstore.FlagUser, true); ec != types.E_NONE {
					t.Fatal(ec)
				}
				want = []types.ObjID{obj}
			}

			reader := newTestExecution()
			reader.Store = store
			reader.StoreTxn = store.BeginSnapshot(0)
			t.Cleanup(reader.StoreTxn.Release)
			requirePlayers(t, reader, want...)

			writer := newTestExecution()
			writer.Store = store
			writer.StoreTxn = store.BeginSnapshot(0)
			writer.IsWizard = true
			t.Cleanup(writer.StoreTxn.Release)
			switch change {
			case "recycle":
				if err := store.Recycle(obj); err != nil {
					t.Fatal(err)
				}
			case "renumber":
				if err := store.Renumber(obj, 1); err != nil {
					t.Fatal(err)
				}
			default:
				target, value := obj, int64(1)
				if change == "create" {
					var ec types.ErrorCode
					target, ec = writer.StoreTxn.CreateObject(nil, 0)
					if ec != types.E_NONE {
						t.Fatal(ec)
					}
				} else if change == "clear" {
					value = 0
				}
				if res := admitTestBuiltin("set_player_flag", writer, []types.Value{types.NewObj(target), types.NewInt(value)}); res.IsError() {
					t.Fatalf("set_player_flag: %v", res.Error)
				}
				if change == "clear" {
					requirePlayers(t, writer)
				} else {
					requirePlayers(t, writer, target)
				}
				if ec := writer.StoreTxn.Commit(); ec != types.E_NONE {
					t.Fatalf("writer commit: %v", ec)
				}
			}

			requirePlayers(t, reader, want...)
			if ec := reader.StoreTxn.SetObjectName(0, "dependent write"); ec != types.E_NONE {
				t.Fatal(ec)
			}
			if ec := reader.StoreTxn.Commit(); ec != types.E_INVARG || !reader.StoreTxn.ValidationFailed() {
				t.Fatalf("reader commit = %v, validation failed = %v", ec, reader.StoreTxn.ValidationFailed())
			}
			if name, ec := direct.ObjectName(0); ec != types.E_NONE || name == "dependent write" {
				t.Fatalf("live marker = %q, error = %v", name, ec)
			}
		})
	}
}

func TestPlayersReadSurvivesBoundaryRenewal(t *testing.T) {
	store := dbstore.NewStore()
	for _, id := range []types.ObjID{0, 1} {
		if err := store.Add(dbstore.NewObject(id, 0)); err != nil {
			t.Fatal(err)
		}
	}
	ctx := newTestExecution()
	ctx.Store = store
	ctx.StoreTxn = store.BeginSnapshot(0)
	t.Cleanup(func() { ctx.StoreTxn.Release() })
	requirePlayers(t, ctx)

	direct := store.DirectTxn()
	if ec := direct.SetObjectName(1, "non-membership change"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	next, _, ec := ctx.StoreTxn.CommitAndRenewCarryingReads()
	if ec != types.E_NONE {
		t.Fatalf("unrelated change invalidated players(): %v", ec)
	}
	ctx.StoreTxn = next

	if ec := direct.SetObjectFlag(1, dbstore.FlagUser, true); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := next.SetObjectName(0, "dependent write"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := next.Commit(); ec != types.E_INVARG || !next.ValidationFailed() {
		t.Fatalf("renewed reader commit = %v, validation failed = %v", ec, next.ValidationFailed())
	}
}
