package vm

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// Toast's OP_CALL_VERB raises E_VERBNF through PUSH_X_NOT_FOUND (execute.cc):
// the message names the receiver and verb, and the value is {receiver, verb}.
func TestVerbNotFoundErrorValue(t *testing.T) {
	tests := []struct {
		name   string
		source string
		want   string
	}{
		// Nightly fuzz ToastDifferential input (issue #1203).
		{"fuzz input", "try return #0:look(); except e (ANY) return e[1..3]; endtry", `{E_VERBNF, "Verb not found: #0:look()", {#0, "look"}}`},
		{"computed name", `try v = "x\"y"; #0:(v)(1); except e (ANY) return e[1..3]; endtry`, `{E_VERBNF, "Verb not found: #0:x\"y()", {#0, "x\"y"}}`},
		{"repeated call site", "r = {}; for i in [1..2] try #0:nope(); except e (ANY) r = {@r, e[3]}; endtry endfor return r;", `{{#0, "nope"}, {#0, "nope"}}`},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result := runBytecodeProgram(t, test.source, newBytecodeVerbStore(), nil)
			if result.Flow != types.FlowReturn || result.Error != types.E_NONE || result.Val.String() != test.want {
				t.Fatalf("result = flow %v, value %v, error %v; want %s", result.Flow, result.Val, result.Error, test.want)
			}
		})
	}
}

func TestVerbPrototypeAndPassReceivers(t *testing.T) {
	store := newBytecodeVerbStore()
	txn := store.DirectTxn()
	prototype, ec := txn.CreateObject([]types.ObjID{0}, 0)
	if ec != types.E_NONE || prototype != 1 {
		t.Fatalf("create prototype: #%d %v", prototype, ec)
	}
	anon, ec := txn.CreateObject([]types.ObjID{prototype}, 0, true)
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	for name, source := range map[string]string{"probe": "return this;", "delegate": "return pass();", ":prefixed": "return verb;"} {
		verb := dbstore.NewVerb([]string{name}, 0, dbstore.VerbExecute|dbstore.VerbDebug, dbstore.VerbArgs{}, []string{source})
		if _, ec := store.AddVerb(prototype, verb); ec != types.E_NONE {
			t.Fatal(ec)
		}
	}
	for name, value := range map[string]types.Value{
		"obj_proto": types.NewObj(prototype), "str_proto": types.NewObj(prototype),
		"int_proto": types.NewAnon(anon), "anonymous_fixture": types.NewAnon(anon),
		"bool_proto": types.NewObj(prototype),
	} {
		if ec := txn.DefineProperty(0, name, dbstore.NewProperty(value, 0, dbstore.PropRead, false, true)); ec != types.E_NONE {
			t.Fatal(ec)
		}
	}
	for _, test := range []struct{ name, source, want string }{
		{"invalid object fallback", `return {#90:probe(), #-1:probe(), #0:test_return()};`, `{#90, #-1, 42}`},
		{"missing verb on #-1", `try return #-1:bad(); except e (ANY) return e[1..3]; endtry`, `{E_VERBNF, "Verb not found: bad", {#-1, "bad"}}`},
		{"no prototype for a BOOL", "return `true:probe() ! ANY';", `E_TYPE`},
		{"colon dropped from verb", `n = ":prefixed"; return {#1:(n)(), #1:(":prefixed")(), "text":(n)()};`, `{"prefixed", "prefixed", "prefixed"}`},
		{"reject anonymous prototype", "return `123:probe() ! ANY';", `E_TYPE`},
		{"direct anonymous dispatch", `return #0.anonymous_fixture:probe() == #0.anonymous_fixture;`, `1`},
		{"numbered pass", `try return #1:delegate(); except e (ANY) return e[1..3]; endtry`, `{E_VERBNF, "Verb not found: #1:delegate()", {#1, "delegate"}}`},
		{"primitive pass", `try return "text":delegate(); except e (ANY) return e[1..3]; endtry`, `{E_VERBNF, "Verb not found: #1:delegate()", {#1, "delegate"}}`},
		{"invalid object prototype pass", `try return #90:delegate(); except e (ANY) return e[1..3]; endtry`, `{E_VERBNF, "Verb not found: #1:delegate()", {#1, "delegate"}}`},
		{"anonymous pass", `try return #0.anonymous_fixture:delegate(); except e (ANY) return e[1..3]; endtry`, `{E_VERBNF, "Verb not found: #-1:delegate()", {#-1, "delegate"}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			result := runBytecodeProgram(t, test.source, store, nil)
			if result.Flow != types.FlowReturn || result.Error != types.E_NONE || result.Val.String() != test.want {
				t.Fatalf("result = %+v, want %s", result, test.want)
			}
		})
	}
}

func TestVerbPrototypeFallbackTracksNumberedReceiverAbsence(t *testing.T) {
	store := newBytecodeVerbStore()
	if ec := store.DirectTxn().DefineProperty(0, "obj_proto", dbstore.NewProperty(types.NewObj(0), 0, dbstore.PropRead, false, true)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	txn := store.BeginSnapshot(0)
	t.Cleanup(txn.Release)
	ctx := task.NewContext()
	ctx.StoreTxn = txn
	result := runBytecodeProgram(t, `return #90:test_return();`, store, ctx)
	if result.Flow != types.FlowReturn || result.Error != types.E_NONE || !result.Val.Equal(types.NewInt(42)) {
		t.Fatalf("prototype call = %+v, want 42", result)
	}
	if ec := txn.SetObjectName(0, "dependent write"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if err := store.Add(dbstore.NewObject(90, 0)); err != nil {
		t.Fatal(err)
	}
	if ec := txn.Commit(); ec != types.E_INVARG || !txn.ValidationFailed() {
		t.Fatalf("commit after receiver appeared = %v, validation failed = %t", ec, txn.ValidationFailed())
	}
}
