package builtins

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func clearPropertyFixture(t testing.TB) *Execution {
	t.Helper()
	store := dbstore.NewStore()
	parent := dbstore.NewObjectBuilder(0)
	parent.SetProperty("visible", dbstore.NewProperty(types.NewInt(5), 0, dbstore.PropRead, false, true))
	parent.SetProperty("private", dbstore.NewProperty(types.NewInt(5), 0, 0, false, true))
	if err := store.Add(parent.Build()); err != nil {
		t.Fatal(err)
	}
	child := dbstore.NewObjectBuilder(1)
	child.SetParents([]types.ObjID{0})
	if err := store.Add(child.Build()); err != nil {
		t.Fatal(err)
	}
	if err := store.Add(dbstore.NewObject(2, 0)); err != nil {
		t.Fatal(err)
	}
	if err := store.Recycle(2); err != nil {
		t.Fatal(err)
	}
	ctx := newTestExecution()
	ctx.Programmer = 1
	ctx.Store = store
	ctx.StoreTxn = store.BeginSnapshot(0)
	t.Cleanup(ctx.StoreTxn.Release)
	return ctx
}

func TestIsClearPropertyLookup(t *testing.T) {
	ctx := clearPropertyFixture(t)
	for _, tc := range []struct {
		obj  types.ObjID
		name string
		want int64
		err  types.ErrorCode
	}{
		{0, "visible", 0, types.E_NONE},
		{1, "visible", 1, types.E_NONE},
		{1, "private", 0, types.E_PERM},
		{1, "absent", 0, types.E_PROPNF},
		{1, "owner", 0, types.E_NONE},
		{2, "visible", 0, types.E_INVARG},
		{99, "owner", 0, types.E_INVARG},
		{99, "visible", 0, types.E_INVARG},
	} {
		got := builtinIsClearProperty(ctx, []types.Value{types.NewObj(tc.obj), types.NewStr(tc.name)})
		if got.Error != tc.err || (tc.err == types.E_NONE && got.Val.Int() != tc.want) {
			t.Errorf("is_clear_property(#%d, %q) = %v, want %d, %s", tc.obj, tc.name, got, tc.want, tc.err)
		}
	}
	args := []types.Value{types.NewObj(1), types.NewStr("visible")}
	if ec := ctx.StoreTxn.SetPropertyValue(1, "visible", types.NewInt(7)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if got := builtinIsClearProperty(ctx, args); got.Error != types.E_NONE || got.Val.Int() != 0 {
		t.Fatalf("staged override: %v", got)
	}
	writable := dbstore.PropRead | dbstore.PropWrite
	if ec := ctx.StoreTxn.SetPropertyInfo(1, "visible", nil, &writable); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if got := builtinClearProperty(ctx, args); got.Error != types.E_NONE {
		t.Fatalf("clear_property: %v", got)
	}
	if got := builtinIsClearProperty(ctx, args); got.Error != types.E_NONE || got.Val.Int() != 1 {
		t.Fatalf("staged clear: %v", got)
	}
}

func TestPropertyBuiltinsTrackNonownerAuthority(t *testing.T) {
	for _, tc := range []struct {
		name string
		perm dbstore.PropertyPerms
	}{
		{"property_info", dbstore.PropRead},
		{"is_clear_property", dbstore.PropRead},
		{"clear_property", dbstore.PropWrite},
	} {
		for _, revokeWizard := range []bool{false, true} {
			name := tc.name + "/property_bit"
			if revokeWizard {
				name = tc.name + "/wizard_flag"
			}
			t.Run(name, func(t *testing.T) {
				fixture := clearPropertyFixture(t)
				store := fixture.Store
				live := store.DirectTxn()
				if ec := live.SetPropertyValue(1, "private", types.NewInt(7)); ec != types.E_NONE {
					t.Fatal(ec)
				}
				if revokeWizard {
					if ec := live.SetObjectFlag(1, dbstore.FlagWizard, true); ec != types.E_NONE {
						t.Fatal(ec)
					}
				} else if ec := live.SetPropertyInfo(1, "private", nil, &tc.perm); ec != types.E_NONE {
					t.Fatal(ec)
				}

				ctx := newTestExecution()
				ctx.Store, ctx.StoreTxn = store, store.BeginSnapshot(0)
				defer ctx.StoreTxn.Release()
				ctx.Programmer, ctx.IsWizard = 1, false
				args := []types.Value{types.NewObj(1), types.NewStr("PrIvAtE")}
				if result := admitTestBuiltin(tc.name, ctx, args); result.IsError() {
					t.Fatalf("authorized nonowner failed: %+v", result)
				}

				if revokeWizard {
					if ec := live.SetObjectFlag(1, dbstore.FlagWizard, false); ec != types.E_NONE {
						t.Fatal(ec)
					}
				} else {
					var denied dbstore.PropertyPerms
					if ec := live.SetPropertyInfo(1, "private", nil, &denied); ec != types.E_NONE {
						t.Fatal(ec)
					}
				}
				if ec := ctx.StoreTxn.SetPropertyValue(0, "visible", types.NewInt(9)); ec != types.E_NONE {
					t.Fatal(ec)
				}
				if ec := ctx.StoreTxn.Commit(); ec != types.E_INVARG || !ctx.StoreTxn.ValidationFailed() {
					t.Fatalf("commit after revocation = %v, conflicts = %+v", ec, ctx.StoreTxn.Conflicts())
				}
				if value, ec := live.PropertyValue(1, "private"); ec != types.E_NONE || value.Int() != 7 {
					t.Fatalf("live override after revocation = %v, %v; want 7", value, ec)
				}
				if value, ec := live.PropertyValue(0, "visible"); ec != types.E_NONE || value.Int() != 5 {
					t.Fatalf("live marker after revocation = %v, %v; want 5", value, ec)
				}
				retry := newTestExecution()
				retry.Store, retry.StoreTxn = store, store.BeginSnapshot(0)
				defer retry.StoreTxn.Release()
				retry.Programmer, retry.IsWizard = 1, true
				if result := admitTestBuiltin(tc.name, retry, args); result.Error != types.E_PERM {
					t.Fatalf("retry with stale wizard context = %+v; want E_PERM", result)
				}
			})
		}
	}
}

func BenchmarkIsClearPropertyLookup(b *testing.B) {
	for _, tc := range []struct {
		label string
		obj   types.ObjID
		prop  string
	}{
		{"defined", 0, "visible"},
		{"inherited", 1, "visible"},
		{"builtin", 1, "owner"},
	} {
		b.Run(tc.label, func(b *testing.B) {
			ctx := clearPropertyFixture(b)
			args := []types.Value{types.NewObj(tc.obj), types.NewStr(tc.prop)}
			for b.Loop() {
				builtinIsClearProperty(ctx, args)
			}
		})
	}
}
