package builtins

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestAnonymousFrameReceiverVisibility(t *testing.T) {
	store := dbstore.NewStore()
	const owner types.ObjID = 1
	id, code := store.DirectTxn().CreateObject(nil, owner, true)
	if code != types.E_NONE {
		t.Fatalf("create anonymous receiver: %v", code)
	}
	for _, test := range []struct {
		name       string
		programmer types.ObjID
		wizard     bool
		receiver   types.Value
		want       types.Value
	}{
		{"owner", owner, false, types.NewAnon(id), types.NewAnon(id)},
		{"wizard", 2, true, types.NewAnon(id), types.NewAnon(id)},
		{"unrelated", 2, false, types.NewAnon(id), types.NewAnon(types.ObjNothing)},
		{"missing", owner, false, types.NewAnon(id + 1), types.NewAnon(types.ObjNothing)},
		{"numbered", 2, false, types.NewObj(0), types.NewObj(0)},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := newTestExecution()
			ctx.Store, ctx.Programmer = store, test.programmer
			setProgrammerWizard(ctx.Context, test.wizard)
			frame := types.ActivationFrame{ThisValue: test.receiver}
			redactAnonymousThis(ctx, &frame)
			if !frame.ThisValue.Equal(test.want) {
				t.Errorf("visible receiver = %v, want %v", frame.ThisValue, test.want)
			}
		})
	}
}

func TestCallersRedactsAnonymousThisFromUnrelatedViewer(t *testing.T) {
	store := dbstore.NewStore()
	if err := store.Add(dbstore.NewObject(0, 0)); err != nil {
		t.Fatalf("add root: %v", err)
	}
	anon, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 1, true)
	if errCode != types.E_NONE {
		t.Fatalf("create anonymous object: %v", errCode)
	}

	taskValue := task.NewState(1, 2, 1000, 1)
	taskValue.PushFrame(types.ActivationFrame{
		This:       anon,
		ThisValue:  types.NewAnon(anon),
		Programmer: 1,
		Verb:       "entry",
		VerbLoc:    0,
		Player:     2,
	})
	taskValue.PushFrame(types.ActivationFrame{
		This:       0,
		ThisValue:  types.NewObj(0),
		Programmer: 2,
		Verb:       "probe",
		VerbLoc:    0,
		Player:     2,
	})

	ctx := newTestExecution()
	ctx.Store = store
	ctx.Task = taskValue
	ctx.Programmer = 2
	ctx.Player = 2
	ctx.Verb = "probe"

	result := admitTestBuiltin("callers", ctx, nil)
	if result.IsError() {
		t.Fatalf("callers failed: %v", result.Error)
	}
	thisValue := result.Val.Get(1).Get(1)
	if thisValue.Type() != types.TYPE_ANON {
		t.Fatalf("redacted this type = %v, want ANON", thisValue.Type())
	}
	if store.DirectTxn().Valid(thisValue.ID()) {
		t.Fatalf("redacted this = %s is still valid", thisValue.String())
	}
}
