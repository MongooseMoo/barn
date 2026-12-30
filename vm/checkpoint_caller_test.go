package vm

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func TestCheckpointRestoresForkCaller(t *testing.T) {
	registry := newCheckpointResumeRegistry(t)
	program, diagnostics := registry.Compiler().CompileMOO([]string{"suspend(0);", "return 42;"})
	if len(diagnostics) != 0 {
		t.Fatal(diagnostics)
	}
	for _, name := range []string{"anonymous", "waif", "numbered"} {
		t.Run(name, func(t *testing.T) {
			store := newCheckpointResumeStore(t)
			caller := types.NewObj(2)
			switch name {
			case "anonymous":
				id, code := store.DirectTxn().CreateObject([]types.ObjID{0}, 2, true)
				if code != types.E_NONE {
					t.Fatal(code)
				}
				caller = types.NewAnon(id)
			case "waif":
				caller = types.NewWaif(0, 2)
				if code := store.DirectTxn().DefineProperty(0, "caller_waif",
					dbstore.NewProperty(caller, 2, dbstore.PropRead, false, true)); code != types.E_NONE {
					t.Fatal(code)
				}
			}
			const driver = "checkpoint_caller_driver"
			if _, code := store.AddVerb(0, dbstore.NewVerb([]string{driver}, 2,
				dbstore.VerbRead|dbstore.VerbExecute, dbstore.VerbArgs{}, []string{"suspend(0);", "return 42;"})); code != types.E_NONE {
				t.Fatal(code)
			}
			session := newTestSessionWithTaskManager(registry)
			defer session.Close()
			info := &types.ForkInfo{
				ThisObj: 0, ThisValue: types.NewObj(0), Player: 2, Caller: 2, Verb: driver, VerbLoc: 0,
				Variables: map[string]types.Value{"caller": caller},
			}
			machine := NewForkVM(store, session, 1, info, program, defaultTickLimit)
			attachSourceFuzzTask(machine, 1)
			runAs(machine, 2, true)
			if result := machine.ExecuteLoop(); result.Flow != types.FlowSuspend {
				t.Fatalf("driver did not suspend: %+v", result)
			}
			if got := machine.callerValue(0); !got.Equal(caller) {
				t.Fatalf("caller before checkpoint = %v, want %v", got, caller)
			}
			snapshot := suspendedSnapshot(machine)
			if len(snapshot.VM.Frames) != 1 {
				t.Fatalf("suspended driver has %d frames, want one", len(snapshot.VM.Frames))
			}
			frame := snapshot.VM.Frames[0]
			for _, value := range frame.Locals {
				if value.Equal(caller) && name != "numbered" {
					t.Fatalf("caller also held in a local: %v", value)
				}
			}
			restored, reloaded, _, saved := reloadCheckpoint(t, machine, store, nil, snapshot)
			got := restored.callerValue(0)
			switch name {
			case "anonymous":
				if _, exists := reloaded.Get(got.Obj()); !got.IsAnonymous() || !exists {
					t.Fatalf("restored caller = %v, want live anonymous object", got)
				}
			case "waif":
				// A load gives every WAIF a new identity, so compare with the
				// property that held the same WAIF.
				held, code := reloaded.DirectTxn().PropertyValue(0, "caller_waif")
				if code != types.E_NONE {
					t.Fatal(code)
				}
				if got.Type() != types.TYPE_WAIF || held.Type() != types.TYPE_WAIF || got.WaifIdentity() != held.WaifIdentity() {
					t.Fatalf("restored caller = %v, want the WAIF its property holds, %v", got, held)
				}
			case "numbered":
				if saved.Frames[0].CallerValue != nil || !got.Equal(caller) {
					t.Fatalf("restored caller = %v, want numbered caller %v", got, caller)
				}
			}
			if result := restored.Resume(); result.Flow != types.FlowReturn || !result.Val.Equal(types.NewInt(42)) {
				t.Fatalf("restored driver did not return 42: %+v", result)
			}
		})
	}
}
