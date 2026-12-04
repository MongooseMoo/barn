package vm

import (
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestTypedForkCallerLivesUntilFrameReturns(t *testing.T) {
	registry := newCheckpointResumeRegistry(t)
	program, diagnostics := registry.Compiler().CompileMOO([]string{"suspend(0);", "return 42;"})
	if len(diagnostics) != 0 {
		t.Fatal(diagnostics)
	}
	if slices.Contains(program.VarNames, "caller") {
		t.Fatal("fixture must not create a caller local")
	}

	for _, mode := range []string{"fork", "restored"} {
		for _, kind := range []string{"anonymous", "waif"} {
			t.Run(mode+"/"+kind, func(t *testing.T) {
				store := newCheckpointResumeStore(t)
				session := newTestSessionWithTaskManager(registry)
				defer session.Close()

				var caller types.Value
				if kind == "anonymous" {
					id, ec := store.DirectTxn().CreateObject(nil, 2, true)
					if ec != types.E_NONE {
						t.Fatal(ec)
					}
					caller = types.NewAnon(id)
				} else {
					caller = types.NewWaif(0, 2)
				}
				machine := NewForkVM(store, session, 1, &types.ForkInfo{
					ThisObj: 0, ThisValue: types.NewObj(0), Player: 2, Caller: 2, Verb: "caller_root", VerbLoc: 0,
					Variables: map[string]types.Value{"caller": caller},
				}, program, defaultTickLimit)
				attachSourceFuzzTask(machine, 1)
				runAs(machine, 2, true)
				if result := machine.ExecuteLoop(); result.Flow != types.FlowSuspend {
					t.Fatalf("fork body did not suspend: %+v", result)
				}
				if mode == "restored" {
					var err error
					machine, err = RestoreVMSnapshot(machine.PersistenceVMSnapshot(), store, session, machine.Context)
					if err != nil {
						t.Fatalf("restore suspended frame: %v", err)
					}
				}

				frame := machine.CurrentFrame()
				if len(machine.Frames) != 1 || frame != machine.Frames[0] || frame.CallerValue == nil || !frame.CallerValue.Equal(caller) {
					t.Fatal("typed caller was not held by the active root frame")
				}
				matchesCaller := func(value types.Value) bool { return value.Equal(caller) }
				if slices.ContainsFunc(frame.Locals, matchesCaller) || slices.ContainsFunc(frame.Args, matchesCaller) ||
					slices.ContainsFunc(machine.Stack[:machine.SP], matchesCaller) {
					t.Fatal("fixture also retains the caller in ordinary VM values")
				}
				var waifs []types.Value
				CollectWaifsFromVM(machine, &waifs)
				anons := make(map[types.ObjID]struct{})
				CollectAnonymousRefsFromVM(machine, anons)
				rooted := slices.ContainsFunc(waifs, matchesCaller)
				if kind == "anonymous" {
					_, rooted = anons[caller.ID()]
				}
				if !rooted {
					t.Error("live root collection missed the typed caller")
				}
				if slices.ContainsFunc(machine.PendingFinalizations, matchesCaller) {
					t.Error("the caller was a finalization candidate before the frame returned")
				}

				result := machine.Resume()
				if result.Flow != types.FlowReturn || !result.Val.Equal(types.NewInt(42)) || machine.CurrentFrame() != nil {
					t.Fatalf("root frame did not return and pop: %+v", result)
				}
				if !slices.ContainsFunc(machine.PendingFinalizations, matchesCaller) {
					t.Error("the popped frame did not queue its caller for finalization")
				}
				if kind == "waif" && !slices.ContainsFunc(machine.TakePendingWaifs(), matchesCaller) {
					t.Error("the popped WAIF caller did not reach the deferred WAIF queue")
				}
			})
		}
	}
}
