package builtins

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func TestResetMaxObjectOwnsCoarseMutationBoundary(t *testing.T) {
	for _, tc := range []struct {
		name             string
		wizard           bool
		stagedRecycle    bool
		refuseBoundary   bool
		wantBoundaryCall int
		wantFlow         types.ControlFlow
		wantError        types.ErrorCode
		wantMax          types.ObjID
	}{
		{name: "denied", wantError: types.E_PERM, wantFlow: types.FlowException, wantMax: 7},
		{name: "refused boundary", wizard: true, stagedRecycle: true, refuseBoundary: true, wantBoundaryCall: 1, wantFlow: types.FlowAbortAttempt, wantMax: 7},
		{name: "committed recycled slot", wizard: true, wantBoundaryCall: 1},
		{name: "staged recycle", wizard: true, stagedRecycle: true, wantBoundaryCall: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := dbstore.NewStore()
			if err := store.Add(dbstore.NewObject(0, 0)); err != nil {
				t.Fatal(err)
			}
			if tc.stagedRecycle {
				if err := store.Add(dbstore.NewObject(7, 0)); err != nil {
					t.Fatal(err)
				}
			} else {
				store.AddRecycledSlot(7)
			}
			ctx := newTestExecution()
			ctx.Store, ctx.Programmer = store, 0
			setProgrammerWizard(ctx.Context, tc.wizard)
			ctx.StoreTxn = store.BeginSnapshot(0)
			t.Cleanup(ctx.StoreTxn.Release)
			if tc.stagedRecycle {
				if handled, ec := ctx.StoreTxn.RecycleObject(7); !handled || ec != types.E_NONE || !store.DirectTxn().Valid(7) {
					t.Fatalf("stage recycle: handled=%t error=%v live=%t", handled, ec, store.DirectTxn().Valid(7))
				}
			}
			boundaryCalls := 0
			ctx.BeforeIrreversibleEffect = func(builtin string) bool {
				if builtin != "reset_max_object" || store.DirectTxn().MaxObject() != 7 {
					t.Fatalf("boundary saw builtin=%s max_object=%d", builtin, store.DirectTxn().MaxObject())
				}
				boundaryCalls++
				return tc.refuseBoundary
			}
			reset, ok := ctx.Registry.GetID("reset_max_object")
			if !ok {
				t.Fatal("reset_max_object missing")
			}
			result := ctx.Session.CallByIDWithExecution(reset, ctx, nil)
			if result.Flow != tc.wantFlow || result.Error != tc.wantError || boundaryCalls != tc.wantBoundaryCall {
				t.Errorf("reset flow=%v error=%v boundary calls=%d, want %v %v %d", result.Flow, result.Error, boundaryCalls, tc.wantFlow, tc.wantError, tc.wantBoundaryCall)
			}
			if live, local := store.DirectTxn().MaxObject(), builtinMaxObject(ctx, nil).Val.ID(); live != tc.wantMax || local != tc.wantMax {
				t.Errorf("max_object live=%d task=%d, want %d", live, local, tc.wantMax)
			}
			if tc.stagedRecycle && store.DirectTxn().Valid(7) != tc.refuseBoundary {
				t.Errorf("staged recycle reached live store=%t, want %t", !store.DirectTxn().Valid(7), !tc.refuseBoundary)
			}
			if marked := tc.wizard && !tc.refuseBoundary; ctx.LiveStoreMutated != marked || ctx.IrreversibleSideEffect {
				t.Errorf("live mutation=%t effect=%t, want %t and false", ctx.LiveStoreMutated, ctx.IrreversibleSideEffect, marked)
			}
		})
	}
}
