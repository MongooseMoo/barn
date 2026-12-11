package vm

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// Toast raises E_PROPNF from OP_GET_PROP and OP_PUT_PROP through
// PUSH_X_NOT_FOUND (execute.cc): the message is "Property not found: #N.name"
// and the value is {#N, name}, for a read and an assignment alike.
func TestPropertyNotFoundErrorValue(t *testing.T) {
	tests := []struct {
		name   string
		source string
		want   string
	}{
		// Nightly fuzz ToastDifferential input (issue #1201): the assignment
		// raised a bare "Property not found" with value 0.
		{"fuzz input", "try #0.p = 5; return {#0.p}; except e (ANY) return e[1..3]; endtry", `{E_PROPNF, "Property not found: #0.p", {#0, "p"}}`},
		{"read", "try return #0.nosuch; except e (ANY) return e[1..3]; endtry", `{E_PROPNF, "Property not found: #0.nosuch", {#0, "nosuch"}}`},
		{"dynamic read", `try return #0.("nosuch"); except e (ANY) return e[1..3]; endtry`, `{E_PROPNF, "Property not found: #0.nosuch", {#0, "nosuch"}}`},
		{"dynamic assignment", `try #0.("nosuch") = 1; except e (ANY) return e[1..3]; endtry`, `{E_PROPNF, "Property not found: #0.nosuch", {#0, "nosuch"}}`},
		{"system property assignment", "try $nosuch = 1; except e (ANY) return e[1..3]; endtry", `{E_PROPNF, "Property not found: #0.nosuch", {#0, "nosuch"}}`},
		{"keyed read", "try return #0.nosuch[1]; except e (ANY) return e[1..3]; endtry", `{E_PROPNF, "Property not found: #0.nosuch", {#0, "nosuch"}}`},
		{"keyed assignment base", "try x = #0; x.nosuch[1] = 1; except e (ANY) return e[1..3]; endtry", `{E_PROPNF, "Property not found: #0.nosuch", {#0, "nosuch"}}`},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store := dbstore.NewStore()
			if err := store.Add(dbstore.NewObject(0, 0)); err != nil {
				t.Fatalf("Add(#0): %v", err)
			}
			result := runBytecodeProgram(t, test.source, store, nil)
			if result.Flow != types.FlowReturn || result.Error != types.E_NONE || result.Val.String() != test.want {
				t.Fatalf("result = flow %v, value %v, error %v; want %s", result.Flow, result.Val, result.Error, test.want)
			}
		})
	}
}

func TestWaifPropertyNotFoundErrorValue(t *testing.T) {
	store := dbstore.NewStore()
	if err := store.Add(dbstore.NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	waif := types.NewWaif(0, 0)
	store.RegisterWaif(0, waif)
	txn := store.DirectTxn()
	if ec := txn.DefineProperty(0, "fixture", dbstore.NewProperty(waif, 0, dbstore.PropRead, false, true)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	for _, test := range []struct {
		name string
		body string
	}{
		{"read", `return w.(name);`},
		{"write", `w.(name) = 7;`},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := `w = #0.fixture; name = "Missing_Waif_Property"; try ` + test.body +
				` except e (E_PROPNF) return e[1..3]; endtry return 0;`
			want := types.NewList([]types.Value{
				types.NewErr(types.E_PROPNF),
				types.NewStr("Property not found: [[class = #0, owner = #0]].Missing_Waif_Property"),
				types.NewList([]types.Value{waif, types.NewStr("Missing_Waif_Property")}),
			})
			result := runBytecodeProgram(t, source, store, nil)
			if result.Flow != types.FlowReturn || result.Error != types.E_NONE || !result.Val.Equal(want) {
				t.Fatalf("result = %+v, want %v", result, want)
			}
		})
	}
}

func TestBuiltinPropertyWriteErrorIsTyped(t *testing.T) {
	store := dbstore.NewStore()
	if err := store.Add(dbstore.NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	machine := NewVM(store, nil)
	machine.Context = &task.Context{Store: store, StoreTxn: store.DirectTxn()}
	machine.Push(types.NewObj(0))
	machine.Push(types.NewObj(0))
	err := machine.executeSetPropNamed("location", true)
	moo, ok := err.(MooError)
	if !ok || moo.Code != types.E_PERM || moo.Error() != "E_PERM: cannot set built-in property location" {
		t.Fatalf("assignment returned %T %v, want typed E_PERM with diagnostic detail", err, err)
	}
	result := runBytecodeProgram(t, "return `#0.location = #0 ! E_PERM => 42';", store, nil)
	if result.Flow != types.FlowReturn || result.Error != types.E_NONE || !result.Val.Equal(types.NewInt(42)) {
		t.Fatalf("caught assignment returned %+v, want 42", result)
	}
}

func TestWaifClassReconciliationErrorsRetainType(t *testing.T) {
	store := dbstore.NewStore()
	machine := NewVM(store, nil)
	machine.Context = &task.Context{Store: store}
	waif := types.NewWaif(0, 0)
	for _, name := range []string{"class", "ordinary"} {
		t.Run(name, func(t *testing.T) {
			for _, err := range []error{machine.getWaifProp(waif, name), machine.setWaifProp(waif, name, types.NewInt(1))} {
				moo, ok := err.(MooError)
				if !ok || moo.Code != types.E_INVARG || moo.Error() != "E_INVARG: WAIF class read" {
					t.Fatalf("reconciliation returned %T %v, want typed E_INVARG", err, err)
				}
			}
		})
	}
}
