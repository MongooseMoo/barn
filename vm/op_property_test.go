package vm

import (
	"testing"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/bytecode"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestBuiltinPropertyPseudoSetMatchesToast(t *testing.T) {
	store := dbstore.NewStore()
	if err := store.Add(dbstore.NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}

	for _, name := range []string{"parent", "children", "player"} {
		if bytecode.IsBuiltinPropertyName(name) {
			t.Fatalf("IsBuiltinPropertyName(%q) = true, want false", name)
		}
		if value, ok := getBuiltinProperty(store.DirectTxn(), 0, name); ok {
			t.Fatalf("getBuiltinProperty(%q) = (%v, true), want false", name, value)
		}
		if handled, errCode := setBuiltinProperty(newTestSession(builtins.NewRegistry()), store.DirectTxn(), 0, name, types.NewInt(1), nil); handled || errCode != types.E_NONE {
			t.Fatalf("setBuiltinProperty(%q) = (%v, %v), want (false, E_NONE)", name, handled, errCode)
		}
	}

	if !bytecode.IsBuiltinPropertyName("last_move") {
		t.Fatalf("IsBuiltinPropertyName(last_move) = false, want true")
	}
	value, ok := getBuiltinProperty(store.DirectTxn(), 0, "last_move")
	if !ok {
		t.Fatalf("getBuiltinProperty(last_move) ok = false, want true")
	}
	if value.Type() != types.TYPE_MAP {
		t.Fatalf("last_move = %T, want MapValue", value)
	}
	handled, errCode := setBuiltinProperty(newTestSession(builtins.NewRegistry()), store.DirectTxn(), 0, "last_move", types.NewList(nil), nil)
	if !handled || errCode != types.E_PERM {
		t.Fatalf("setBuiltinProperty(last_move) = (%v, %v), want (true, E_PERM)", handled, errCode)
	}
}

func TestBuiltinPropertyWritePermissions(t *testing.T) {
	tests := []struct {
		name  string
		value types.Value
	}{
		{"name", types.NewStr("renamed")},
		{"owner", types.NewObj(2)},
		{"programmer", types.NewInt(1)},
		{"wizard", types.NewInt(1)},
		{"r", types.NewInt(1)},
		{"w", types.NewInt(1)},
		{"f", types.NewInt(1)},
		{"a", types.NewInt(1)},
		{"location", types.NewObj(1)},
		{"contents", types.NewList(nil)},
		{"last_move", types.NewMap(nil)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := builtinPropertyTestStore(t, false)
			ctx := &task.Context{Programmer: 2, Store: store}
			handled, errCode := setBuiltinProperty(newTestSession(builtins.NewRegistry()), store.DirectTxn(), 1, tt.name, tt.value, ctx)
			if !handled || errCode != types.E_PERM {
				t.Fatalf("setBuiltinProperty(%q) = (%v, %v), want (true, E_PERM)", tt.name, handled, errCode)
			}
		})
	}
}

func TestBuiltinPropertyOwnerAndWizardRules(t *testing.T) {
	for _, name := range []string{"name", "r", "w", "f", "a"} {
		t.Run("owner_can_set_"+name, func(t *testing.T) {
			store := builtinPropertyTestStore(t, false)
			value := types.NewInt(1)
			if name == "name" {
				value = types.NewStr("renamed")
			}
			if _, errCode := setBuiltinProperty(newTestSession(builtins.NewRegistry()), store.DirectTxn(), 1, name, value, &task.Context{Programmer: 1, Store: store}); errCode != types.E_NONE {
				t.Fatalf("owner setting %q returned %v", name, errCode)
			}
		})
	}

	for _, name := range []string{"owner", "programmer", "wizard"} {
		t.Run("owner_cannot_set_"+name, func(t *testing.T) {
			store := builtinPropertyTestStore(t, false)
			value := types.NewInt(1)
			if name == "owner" {
				value = types.NewObj(2)
			}
			if _, errCode := setBuiltinProperty(newTestSession(builtins.NewRegistry()), store.DirectTxn(), 1, name, value, &task.Context{Programmer: 1, Store: store}); errCode != types.E_PERM {
				t.Fatalf("owner setting %q returned %v, want E_PERM", name, errCode)
			}
		})
	}

	store := builtinPropertyTestStore(t, true)
	if _, errCode := setBuiltinProperty(newTestSession(builtins.NewRegistry()), store.DirectTxn(), 1, "name", types.NewStr("renamed"), &task.Context{Programmer: 1, Store: store}); errCode != types.E_PERM {
		t.Fatalf("owner renaming player returned %v, want E_PERM", errCode)
	}
	setTestWizardFlag(store, 0, true)
	wizard := &task.Context{Programmer: 0, Store: store}
	if _, errCode := setBuiltinProperty(newTestSession(builtins.NewRegistry()), store.DirectTxn(), 1, "wizard", types.NewInt(1), wizard); errCode != types.E_NONE {
		t.Fatalf("wizard setting wizard returned %v", errCode)
	}
}

func TestBuiltinPropertyErrorOrdering(t *testing.T) {
	store := builtinPropertyTestStore(t, false)
	nonWizard := &task.Context{Programmer: 2, Store: store}
	if _, errCode := setBuiltinProperty(newTestSession(builtins.NewRegistry()), store.DirectTxn(), 1, "owner", types.NewInt(1), nonWizard); errCode != types.E_TYPE {
		t.Fatalf("invalid owner value returned %v, want E_TYPE before E_PERM", errCode)
	}
	if _, errCode := setBuiltinProperty(newTestSession(builtins.NewRegistry()), store.DirectTxn(), 1, "name", types.NewInt(1), nonWizard); errCode != types.E_TYPE {
		t.Fatalf("invalid name value returned %v, want E_TYPE before E_PERM", errCode)
	}
	if _, errCode := setBuiltinProperty(newTestSession(builtins.NewRegistry()), store.DirectTxn(), 1, "wizard", types.NewStr("truthy"), nonWizard); errCode != types.E_PERM {
		t.Fatalf("non-wizard wizard assignment returned %v, want E_PERM before value handling", errCode)
	}
}

func TestBuiltinPropertyProtectionOption(t *testing.T) {
	store := builtinPropertyTestStore(t, false)
	options := dbstore.NewObject(3, 0)
	if err := store.Add(options); err != nil {
		t.Fatalf("Add server options: %v", err)
	}
	if errCode := store.DirectTxn().DefineProperty(3, "protect_r", dbstore.NewProperty(types.NewInt(1), 0, dbstore.PropRead, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty(protect_r): %v", errCode)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "server_options", dbstore.NewProperty(types.NewObj(3), 0, dbstore.PropRead, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty(server_options): %v", errCode)
	}
	registry := builtins.NewRegistry()
	session := newTestSession(registry)
	session.LoadProtectedBuiltinsFromStore(store)

	ctx := &task.Context{Programmer: 1, Store: store}
	if _, errCode := setBuiltinProperty(session, store.DirectTxn(), 1, "r", types.NewInt(1), ctx); errCode != types.E_PERM {
		t.Fatalf("owner setting protected r returned %v, want E_PERM", errCode)
	}
	// A task that has reloaded the options writes under its own flags.
	ctx.ServerOptions = &task.PendingServerOptions{ProtectedBuiltins: map[string]bool{"name": true}}
	if _, errCode := setBuiltinProperty(session, store.DirectTxn(), 1, "name", types.NewStr("x"), ctx); errCode != types.E_PERM {
		t.Fatalf("owner setting just protected name returned %v, want E_PERM", errCode)
	}
	if _, errCode := setBuiltinProperty(session, store.DirectTxn(), 1, "r", types.NewInt(1), ctx); errCode != types.E_NONE {
		t.Fatalf("owner setting r no longer protected returned %v, want E_NONE", errCode)
	}
	ctx.ServerOptions = nil

	machine := NewVM(store, session)
	machine.Context = ctx
	ctx.StoreTxn = store.DirectTxn()
	for _, tt := range []struct {
		name, key string
		object    types.ObjID
		wizard    bool
		options   *task.PendingServerOptions
		access    propAccess
		want      types.ErrorCode
	}{
		{name: "owner and mixed-case protected property", key: "R", object: 1, want: types.E_PERM},
		{name: "wizard reads protected property", key: "R", object: 1, wizard: true},
		{name: "owner reads unprotected property", key: "name", object: 1},
		{name: "invalid receiver takes precedence", key: "R", object: 999, want: types.E_INVIND},
		{
			name: "reload clears published protection", key: "R", object: 1,
			options: &task.PendingServerOptions{ProtectedBuiltins: map[string]bool{}},
		},
		{
			name: "reload protects keyed read", key: "Last_Move", object: 1, access: propKeyRead,
			options: &task.PendingServerOptions{ProtectedBuiltins: map[string]bool{"last_move": true}},
			want:    types.E_PERM,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			setTestWizardFlag(store, ctx.Programmer, tt.wizard)
			ctx.ServerOptions = tt.options
			machine.Push(types.NewObj(tt.object))
			err := machine.executeGetPropAccess(tt.key, true, tt.access)
			if tt.want == types.E_NONE {
				if err != nil {
					t.Fatal(err)
				}
				machine.Pop()
			} else if err == nil || errorCode(err) != tt.want {
				t.Fatalf("read returned %v, want %s", err, tt.want)
			}
		})
	}
}

func builtinPropertyTestStore(t *testing.T, user bool) *dbstore.Store {
	t.Helper()
	store := dbstore.NewStore()
	for _, id := range []types.ObjID{0, 1, 2} {
		obj := dbstore.NewObject(id, id)
		if err := store.Add(obj); err != nil {
			t.Fatalf("Add(%d): %v", id, err)
		}
		if id == 1 && user {
			if errCode := store.DirectTxn().SetObjectFlag(id, dbstore.FlagUser, true); errCode != types.E_NONE {
				t.Fatalf("SetObjectFlag(%d): %v", id, errCode)
			}
		}
	}
	return store
}
