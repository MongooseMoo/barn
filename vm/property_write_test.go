package vm

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// runPropertyWriteProgram runs code as programmer (a wizard when wizard is
// set) on propertyReadTestStore, through the store's direct transaction or,
// with snapshot set, in a task snapshot transaction. classified false clears
// the compiler's built-in name classification, as for a program restored from
// a database, so static names are classified at run time.
func runPropertyWriteProgram(t *testing.T, code string, programmer types.ObjID, wizard, snapshot, classified bool) types.Result {
	t.Helper()
	store := propertyReadTestStore(t)
	registry := BuildVMRegistry()
	compiled, diagnostics := registry.Compiler().CompileMOO([]string{code})
	if len(diagnostics) > 0 {
		t.Fatalf("CompileMOO: %v", diagnostics[0])
	}
	prog := *compiled
	if !classified {
		prog.BuiltinPropertyConstants = nil
	}
	ctx := task.NewContext()
	ctx.Programmer = programmer
	ctx.Store = store
	setTestWizardFlag(store, programmer, wizard)
	if snapshot {
		ctx.StoreTxn = store.BeginSnapshot(0)
		defer func() { ctx.StoreTxn.Release() }()
	}
	machine := NewVM(store, newTestSession(registry))
	machine.Context = ctx
	machine.Task = task.NewState(1, 0, 30000, 1)
	return machine.Run(&prog)
}

var propertyWriteModes = []struct {
	name                 string
	snapshot, classified bool
}{
	{"direct", false, true},
	{"snapshot", true, true},
	{"snapshot/unclassified", true, false},
}

// Assignments reach built-in and ordinary properties by static and dynamic
// names of any case, and a later read sees what they wrote.
func TestPropertyWriteNameClassification(t *testing.T) {
	cases := []struct {
		code string
		want string
	}{
		{`#1.foo = 5; return #1.foo;`, `5`},
		{`#1.FOO = 5; return #1.foo;`, `5`},
		{`#1.("foo") = 5; return #1.foo;`, `5`},
		{`#0.foo = 5; #0.foo = 5; return {#0.foo, #1.foo};`, `{5, 5}`},
		{`#0.foo = 5; #1.foo = 6; #0.foo = 7; return {#0.foo, #1.foo};`, `{7, 6}`},
		{`#1.name = "X"; return #1.name;`, `"X"`},
		{`#1.("NAME") = "X"; return #1.name;`, `"X"`},
		{`#1.r = 1; return {#1.r, #1.w, #1.f, #1.a};`, `{1, 0, 0, 0}`},
		{`#1.w = 1; return {#1.r, #1.w, #1.f, #1.a};`, `{0, 1, 0, 0}`},
		{`#1.f = 1; return {#1.r, #1.w, #1.f, #1.a};`, `{0, 0, 1, 0}`},
		{`#1.A = 1; return {#1.r, #1.w, #1.f, #1.a};`, `{0, 0, 0, 1}`},
		{`#0.("R") = 0; return #0.r;`, `0`},
		{`#1.m["k"] = 3; return #1.m["k"];`, `3`},
	}
	for _, mode := range propertyWriteModes {
		for _, tc := range cases {
			t.Run(mode.name+"/"+tc.code, func(t *testing.T) {
				result := runPropertyWriteProgram(t, tc.code, 0, true, mode.snapshot, mode.classified)
				if result.Flow != types.FlowReturn || result.Val.String() != tc.want {
					t.Fatalf("flow %v, error %s, val %v; want %s", result.Flow, result.Error, result.Val, tc.want)
				}
			})
		}
	}
}

// Assignment errors, for a programmer who is neither a wizard nor the owner of
// the properties: E_INVIND before the name is considered, E_PROPNF for a name
// nothing defines, E_PERM for a slot without w, E_TYPE for a non-object.
func TestPropertyWriteErrors(t *testing.T) {
	cases := []struct {
		code string
		want types.ErrorCode
	}{
		{`#99.foo = 1;`, types.E_INVIND},
		{`#99.name = 1;`, types.E_INVIND},
		{`#99.("foo") = 1;`, types.E_INVIND},
		{`#2.foo = 1;`, types.E_INVIND},
		{`#2.("name") = 1;`, types.E_INVIND},
		{`#1.nope = 1;`, types.E_PROPNF},
		{`#1.("nope") = 1;`, types.E_PROPNF},
		{`#1.foo = 1;`, types.E_PERM},
		{`#0.foo = 42;`, types.E_PERM},
		{`#1.secret = 1;`, types.E_PERM},
		{`#1.location = #0;`, types.E_PERM},
		{`#1.r = 1;`, types.E_PERM},
		{`x = 5; x.foo = 1;`, types.E_TYPE},
	}
	for _, mode := range propertyWriteModes {
		for _, tc := range cases {
			t.Run(mode.name+"/"+tc.code, func(t *testing.T) {
				requireError(t, runPropertyWriteProgram(t, tc.code, 1, false, mode.snapshot, mode.classified), tc.want)
			})
		}
	}
}

// The owner of a slot may write it without w; a refused write leaves the
// value alone.
func TestPropertyWriteOwnerAndRefusal(t *testing.T) {
	for _, mode := range propertyWriteModes {
		t.Run(mode.name, func(t *testing.T) {
			result := runPropertyWriteProgram(t, `#0.secret = 8; #1.foo = 9; return {#0.secret, #1.foo};`, 0, false, mode.snapshot, mode.classified)
			if result.Flow != types.FlowReturn || result.Val.String() != `{8, 9}` {
				t.Fatalf("owner write: flow %v, error %s, val %v", result.Flow, result.Error, result.Val)
			}
			result = runPropertyWriteProgram(t, `try #0.foo = 1; except (E_PERM) endtry return #0.foo;`, 1, false, mode.snapshot, mode.classified)
			if result.Flow != types.FlowReturn || result.Val.String() != `42` {
				t.Fatalf("refused write: flow %v, error %s, val %v", result.Flow, result.Error, result.Val)
			}
		})
	}
}

// A refused write depends on the permissions it was refused by, and not on the
// value in the slot: only a concurrent change to the former fails the commit.
func TestRefusedPropertyWriteDependsOnPermissions(t *testing.T) {
	registry := BuildVMRegistry()
	prog, diagnostics := registry.Compiler().CompileMOO([]string{`try #0.foo = 1; except (E_PERM) endtry`})
	if len(diagnostics) > 0 {
		t.Fatalf("CompileMOO: %v", diagnostics[0])
	}
	writable := dbstore.PropRead | dbstore.PropWrite
	for _, c := range []struct {
		name   string
		change func(*dbstore.StoreTxn) types.ErrorCode
		lose   bool
	}{
		{"value", func(tx *dbstore.StoreTxn) types.ErrorCode { return tx.SetPropertyValue(0, "foo", types.NewInt(43)) }, false},
		{"permissions", func(tx *dbstore.StoreTxn) types.ErrorCode { return tx.SetPropertyInfo(0, "foo", nil, &writable) }, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			store := propertyReadTestStore(t)
			ctx := task.NewContext()
			ctx.Programmer = 1
			ctx.Store = store
			ctx.StoreTxn = store.BeginSnapshot(0)
			defer func() { ctx.StoreTxn.Release() }()
			machine := NewVM(store, newTestSession(registry))
			machine.Context = ctx
			machine.Task = task.NewState(1, 0, 30000, 1)
			if result := machine.Run(prog); result.Flow == types.FlowException {
				t.Fatalf("program raised %s", result.Error)
			}

			other := store.BeginSnapshot(0)
			defer other.Release()
			if errCode := c.change(other); errCode != types.E_NONE {
				t.Fatalf("change: %v", errCode)
			}
			if errCode := other.Commit(); errCode != types.E_NONE {
				t.Fatalf("other Commit: %v", errCode)
			}

			// Stage a write elsewhere so the commit validates its reads.
			if errCode := ctx.StoreTxn.SetPropertyValue(1, "secret", types.NewInt(1)); errCode != types.E_NONE {
				t.Fatalf("SetPropertyValue #1.secret: %v", errCode)
			}
			if errCode := ctx.StoreTxn.Commit(); c.lose != (errCode != types.E_NONE) {
				t.Fatalf("Commit = %v, want a validation failure: %v", errCode, c.lose)
			}
			if got, _ := store.DirectTxn().PropertyValue(1, "secret"); c.lose == got.Identical(types.NewInt(1)) {
				t.Fatalf("#1.secret = %v after commit, lost: %v", got, c.lose)
			}
		})
	}
}
