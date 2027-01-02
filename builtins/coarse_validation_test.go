package builtins

import (
	"context"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// coarseValidationContext is a non-wizard task (programmer #1) holding one
// staged decentralized create, with a boundary hook that counts crossings.
// #0 is a wizard-owned object carrying verb "look"; #1 is the programmer's own
// object; #2 is owned by #0 and neither writable nor fertile.
func coarseValidationContext(t testing.TB) (*Execution, *dbstore.Store, *int) {
	t.Helper()
	ctx, store := verbMetadataTxnTestContext(t)
	addTxnObject(t, store, 1, 1, dbstore.FlagProgrammer)
	addTxnObject(t, store, 2, 0)
	ctx.StoreTxn.Release()
	ctx.StoreTxn = store.BeginSnapshot(0)
	ctx.Player = 1
	ctx.Programmer = 1
	if _, errCode := ctx.StoreTxn.CreateObject([]types.ObjID{1}, 1); errCode != types.E_NONE {
		t.Fatalf("stage CreateObject: %v", errCode)
	}
	crossings := 0
	ctx.BeforeIrreversibleEffect = func(string) bool {
		crossings++
		return false
	}
	return ctx, store, &crossings
}

func verbInfoArg(owner types.ObjID, names string) types.Value {
	return types.NewList([]types.Value{types.NewObj(owner), types.NewStr("rxd"), types.NewStr(names)})
}

func verbArgsArg(dobj, prep, iobj string) types.Value {
	return types.NewList([]types.Value{types.NewStr(dobj), types.NewStr(prep), types.NewStr(iobj)})
}

// TestFailingCoarseBuiltinsDoNotCrossBoundary pins issue #1298: a coarse
// builtin that fails its argument, permission or existence checks returns the
// same error as before without taking the commit gate or flushing the task's
// staged writes to live.
func TestFailingCoarseBuiltinsDoNotCrossBoundary(t *testing.T) {
	cases := []struct {
		name string
		fn   func(*Execution, []types.Value) types.Result
		args []types.Value
		want types.ErrorCode
	}{
		{"renumber_no_args", builtinRenumber, nil, types.E_ARGS},
		{"renumber_type", builtinRenumber, []types.Value{types.NewInt(2)}, types.E_TYPE},
		{"renumber_invalid", builtinRenumber, []types.Value{types.NewObj(99)}, types.E_INVARG},
		{"renumber_nonwizard", builtinRenumber, []types.Value{types.NewObj(2)}, types.E_PERM},
		{"recreate_invalid_slot", builtinRecreate, []types.Value{types.NewObj(5), types.NewObj(1)}, types.E_INVARG},
		{"recreate_no_args", builtinRecreate, nil, types.E_ARGS},
		{"chparent_type", builtinChparent, []types.Value{types.NewObj(2), types.NewStr("x")}, types.E_TYPE},
		{"chparent_invalid", builtinChparent, []types.Value{types.NewObj(99), types.NewObj(1)}, types.E_INVARG},
		{"chparent_nonowner", builtinChparent, []types.Value{types.NewObj(2), types.NewObj(1)}, types.E_PERM},
		{"chparents_badlist", builtinChparents, []types.Value{types.NewObj(1), types.NewList([]types.Value{types.NewInt(1)})}, types.E_TYPE},
		{"chparents_nonowner", builtinChparents, []types.Value{types.NewObj(2), types.NewList([]types.Value{types.NewObj(1)})}, types.E_PERM},
		{"add_verb_args", builtinAddVerb, []types.Value{types.NewObj(0)}, types.E_ARGS},
		{"add_verb_badargspec", builtinAddVerb, []types.Value{types.NewObj(1), verbInfoArg(1, "x"), verbArgsArg("bogus", "none", "none")}, types.E_INVARG},
		{"add_verb_nonowner", builtinAddVerb, []types.Value{types.NewObj(2), verbInfoArg(1, "x"), verbArgsArg("none", "none", "none")}, types.E_PERM},
		{"set_verb_info_missing", builtinSetVerbInfo, []types.Value{types.NewObj(0), types.NewStr("missing"), verbInfoArg(0, "x")}, types.E_VERBNF},
		{"set_verb_info_nonowner", builtinSetVerbInfo, []types.Value{types.NewObj(0), types.NewStr("look"), verbInfoArg(1, "look")}, types.E_PERM},
		{"set_verb_args_missing", builtinSetVerbArgs, []types.Value{types.NewObj(0), types.NewStr("missing"), verbArgsArg("none", "none", "none")}, types.E_VERBNF},
		{"set_verb_args_badprep", builtinSetVerbArgs, []types.Value{types.NewObj(0), types.NewStr("look"), verbArgsArg("none", "bogus", "none")}, types.E_INVARG},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, _, crossings := coarseValidationContext(t)
			defer func() { ctx.StoreTxn.Release() }()
			result := tc.fn(ctx, tc.args)
			if !result.IsError() || result.Error != tc.want {
				t.Fatalf("result = %+v, want %v", result, tc.want)
			}
			if *crossings != 0 {
				t.Errorf("failing call crossed the irreversible-effect boundary %d time(s)", *crossings)
			}
			if ctx.LiveStoreMutated {
				t.Error("failing call flushed staged writes to live")
			}
			if !ctx.StoreTxn.HasStagedTopology() {
				t.Error("failing call dropped the staged create")
			}
		})
	}
}

// TestSucceedingCoarseBuiltinsCrossBoundary checks the other side: a call
// that passes its checks still crosses the boundary once before it mutates
// the live store.
func TestSucceedingCoarseBuiltinsCrossBoundary(t *testing.T) {
	cases := []struct {
		name string
		fn   func(*Execution, []types.Value) types.Result
		args []types.Value
	}{
		{"renumber", builtinRenumber, []types.Value{types.NewObj(2)}},
		{"reset_max_object", builtinResetMaxObject, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, _, crossings := coarseValidationContext(t)
			defer func() { ctx.StoreTxn.Release() }()
			ctx.Programmer = 0
			setProgrammerWizard(ctx.Context, true)
			result := tc.fn(ctx, tc.args)
			if result.IsError() {
				t.Fatalf("result = %+v, want success", result)
			}
			if *crossings != 1 {
				t.Errorf("crossings = %d, want 1", *crossings)
			}
			if !ctx.LiveStoreMutated {
				t.Error("succeeding call did not mark the task live-mutated")
			}
		})
	}
}

// TestCoarseBuiltinAbortsWhenBoundaryRequestsRetry: when the
// boundary asks for a re-run, a call whose checks pass returns the abort
// without mutating anything.
func TestCoarseBuiltinAbortsWhenBoundaryRequestsRetry(t *testing.T) {
	ctx, store, _ := coarseValidationContext(t)
	defer func() { ctx.StoreTxn.Release() }()
	maxObject := store.DirectTxn().MaxObject()
	ctx.BeforeIrreversibleEffect = func(string) bool {
		ctx.ConflictRetryRequested = true
		return true
	}
	ctx.Programmer = 0
	setProgrammerWizard(ctx.Context, true)
	result := builtinRenumber(ctx, []types.Value{types.NewObj(2)})
	if result.Flow != types.FlowAbortAttempt {
		t.Fatalf("result = %+v, want abort", result)
	}
	if ctx.LiveStoreMutated || store.DirectTxn().MaxObject() != maxObject {
		t.Error("aborted renumber reached the live store")
	}
}

// BenchmarkFailingChparent is a non-wizard chparent that fails E_PERM
// while the task holds one staged create (issue #1298).
func BenchmarkFailingChparent(b *testing.B) {
	ctx, store, _ := coarseValidationContext(b)
	ctx.StoreTxn.Release()
	args := []types.Value{types.NewObj(2), types.NewObj(1)}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ctx.StoreTxn = store.BeginSnapshot(0)
		ctx.LiveStoreMutated = false
		if _, errCode := ctx.StoreTxn.CreateObject([]types.ObjID{1}, 1); errCode != types.E_NONE {
			b.Fatalf("stage CreateObject: %v", errCode)
		}
		if result := builtinChparent(ctx, args); result.Error != types.E_PERM {
			b.Fatalf("result = %+v, want E_PERM", result)
		}
		ctx.StoreTxn.Release()
	}
}

// BenchmarkChparent is a wizard chparent that leaves #1 without a parent, as it
// was: every check passes and the call stages the change.
func BenchmarkChparent(b *testing.B) {
	ctx, store, _ := coarseValidationContext(b)
	ctx.StoreTxn.Release()
	ctx.Programmer = 0
	setProgrammerWizard(ctx.Context, true)
	args := []types.Value{types.NewObj(1), types.NewObj(types.ObjNothing)}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ctx.StoreTxn = store.BeginSnapshot(0)
		ctx.LiveStoreMutated = false
		if result := builtinChparent(ctx, args); result.IsError() {
			b.Fatalf("result = %+v, want success", result)
		}
		ctx.StoreTxn.Release()
	}
}

// TestCoarseBuiltinPermissionRevokedBeforeBoundaryRetries: the permission
// checks now run before the boundary, so their reads must be in the read set
// the boundary validates. A revocation committed between the checks and the
// boundary makes the boundary's renewal fail, and the call aborts for a re-run
// without mutating the live store.
func TestCoarseBuiltinPermissionRevokedBeforeBoundaryRetries(t *testing.T) {
	cases := []struct {
		name   string
		fn     func(*Execution, []types.Value) types.Result
		args   []types.Value
		revoke func(*testing.T, *dbstore.Store)
		check  func(*testing.T, *dbstore.Store)
	}{
		{
			// Only a slot this task recycled sends recreate to the live store.
			name: "recreate_parent_fertile",
			fn: func(ctx *Execution, args []types.Value) types.Result {
				if errCode := ctx.StoreTxn.RecycleObject(args[0].ID(), nil); errCode != types.E_NONE {
					return types.Err(errCode)
				}
				return builtinRecreate(ctx, args)
			},
			args: []types.Value{types.NewObj(1), types.NewObj(3)},
			revoke: func(t *testing.T, store *dbstore.Store) {
				if errCode := store.DirectTxn().SetObjectFlag(3, dbstore.FlagFertile, false); errCode != types.E_NONE {
					t.Fatalf("revoke fertile flag: %v", errCode)
				}
			},
			check: func(t *testing.T, store *dbstore.Store) {
				if parents, errCode := store.DirectTxn().Parents(1); errCode != types.E_NONE || len(parents) != 0 {
					t.Errorf("recreate ran after its permission was revoked: parents %v, %v", parents, errCode)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, store, _ := coarseValidationContext(t)
			addTxnObject(t, store, 3, 0, dbstore.FlagFertile)
			ctx.StoreTxn.Release()
			ctx.StoreTxn = store.BeginSnapshot(0)
			defer func() { ctx.StoreTxn.Release() }()
			ctx.BeforeIrreversibleEffect = func(string) bool {
				tc.revoke(t, store)
				next, _, errCode := ctx.StoreTxn.CommitAndRenewCarryingReads()
				if errCode == types.E_NONE {
					ctx.StoreTxn = next
					return false
				}
				if ctx.StoreTxn.ValidationFailed() {
					ctx.ConflictRetryRequested = true
					return true
				}
				return false
			}
			result := tc.fn(ctx, tc.args)
			if result.Flow != types.FlowAbortAttempt {
				t.Fatalf("result = %+v, want abort for re-run", result)
			}
			if ctx.LiveStoreMutated {
				t.Error("aborted call marked the task live-mutated")
			}
			tc.check(t, store)

			ctx.StoreTxn.Release()
			ctx.StoreTxn = store.BeginSnapshot(0)
			ctx.ConflictRetryRequested = false
			ctx.BeforeIrreversibleEffect = func(string) bool {
				t.Fatal("the fresh attempt crossed the boundary after permission was revoked")
				return false
			}
			if result := tc.fn(ctx, tc.args); result.Flow != types.FlowException || result.Error != types.E_PERM {
				t.Fatalf("fresh attempt returned %+v, want E_PERM", result)
			}
			tc.check(t, store)
		})
	}
}

func TestCoarseBuiltinRefusesBoundaryConflictWithoutRetry(t *testing.T) {
	ctx, store, _ := coarseValidationContext(t)
	addTxnObject(t, store, 3, 0, dbstore.FlagFertile)
	ctx.StoreTxn.Release()
	ctx.StoreTxn = store.BeginSnapshot(0)
	defer func() { ctx.StoreTxn.Release() }()
	created, errCode := ctx.StoreTxn.CreateObject(nil, 1)
	if errCode != types.E_NONE {
		t.Fatalf("stage create: %v", errCode)
	}
	if fertile, errCode := ctx.StoreTxn.HasObjectFlag(3, dbstore.FlagFertile); errCode != types.E_NONE || !fertile {
		t.Fatalf("read fertile flag: %v, %v", fertile, errCode)
	}

	// A standalone hook validates under the gate but cannot ask the runtime
	// to rerun. It keeps its failed transaction and returns false.
	ctx.BeforeIrreversibleEffect = func(string) bool {
		if errCode := store.DirectTxn().SetObjectFlag(3, dbstore.FlagFertile, false); errCode != types.E_NONE {
			t.Fatalf("revoke fertile flag: %v", errCode)
		}
		grant, err := store.AcquireExclusive(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { grant.Release() })
		ctx.StoreTxn.BindExclusiveGrant(grant)
		next, published, errCode := ctx.StoreTxn.CommitAndRenewCarryingReads()
		if errCode != types.E_INVARG || published || next != ctx.StoreTxn || !next.ValidationFailed() {
			t.Fatalf("boundary = error %v, published %v, same transaction %v, want failed validation", errCode, published, next == ctx.StoreTxn)
		}
		return false
	}

	ctx.Programmer = 0
	setProgrammerWizard(ctx.Context, true)
	result := builtinRenumber(ctx, []types.Value{types.NewObj(3)})
	if result.Flow != types.FlowException || result.Error != types.E_INVARG {
		t.Fatalf("renumber returned %+v, want stale transaction error", result)
	}
	if ctx.LiveStoreMutated || store.DirectTxn().Valid(created) {
		t.Fatal("failed coarse boundary published the staged create")
	}
}

func TestCoarsePreflightFailuresRetainReadDependencies(t *testing.T) {
	for _, name := range []string{"missing_object", "missing_verb_index"} {
		t.Run(name, func(t *testing.T) {
			ctx, store, crossings := coarseValidationContext(t)
			ctx.StoreTxn.Release()
			ctx.StoreTxn = store.BeginSnapshot(0)
			defer func() { ctx.StoreTxn.Release() }()
			ctx.Programmer = 0
			setProgrammerWizard(ctx.Context, true)
			target := store.NextID()
			if name == "missing_object" {
				if result := builtinRenumber(ctx, []types.Value{types.NewObj(target)}); result.Error != types.E_INVARG {
					t.Fatalf("missing object: %+v", result)
				}
				addTxnObject(t, store, target, 0)
			} else {
				args := []types.Value{types.NewObj(0), types.NewInt(2), verbArgsArg("none", "none", "none")}
				if result := builtinSetVerbArgs(ctx, args); result.Error != types.E_VERBNF {
					t.Fatalf("missing numeric verb: %+v", result)
				}
				verb := dbstore.NewVerb([]string{"another"}, 0, dbstore.VerbRead, dbstore.VerbArgs{This: "none", Prep: "none", That: "none"}, nil)
				if _, errCode := store.AddVerb(0, verb); errCode != types.E_NONE {
					t.Fatalf("add second verb: %v", errCode)
				}
			}
			if *crossings != 0 {
				t.Fatalf("failed preflight crossed the boundary %d times", *crossings)
			}
			if errCode := ctx.StoreTxn.SetObjectFlag(1, dbstore.FlagWrite, true); errCode != types.E_NONE {
				t.Fatalf("stage dependent write: %v", errCode)
			}
			if errCode := ctx.StoreTxn.Commit(); errCode != types.E_INVARG || !ctx.StoreTxn.ValidationFailed() {
				t.Fatalf("commit = %v, validation failed = %v, want stale preflight rejection", errCode, ctx.StoreTxn.ValidationFailed())
			}
			if written, errCode := store.DirectTxn().HasObjectFlag(1, dbstore.FlagWrite); errCode != types.E_NONE || written {
				t.Fatalf("dependent flag committed: %v, %v", written, errCode)
			}
		})
	}
}

// The verb builtins stage their edit without crossing the boundary, so another
// task can commit meanwhile. A permission that one of those commits revokes
// makes this task's commit lose, and the re-run sees E_PERM.
func TestStagedVerbEditPermissionRevokedBeforeCommit(t *testing.T) {
	cases := []struct {
		name   string
		fn     func(*Execution, []types.Value) types.Result
		args   []types.Value
		revoke func(*testing.T, *dbstore.Store)
		check  func(*testing.T, *dbstore.Store)
	}{
		{
			name: "add_verb_object_write_flag",
			fn:   builtinAddVerb,
			args: []types.Value{types.NewObj(3), verbInfoArg(1, "x"), verbArgsArg("none", "none", "none")},
			revoke: func(t *testing.T, store *dbstore.Store) {
				if errCode := store.DirectTxn().SetObjectFlag(3, dbstore.FlagWrite, false); errCode != types.E_NONE {
					t.Fatalf("revoke write flag: %v", errCode)
				}
			},
			check: func(t *testing.T, store *dbstore.Store) {
				if _, err := store.DirectTxn().FindVerbOnObject(3, "x"); err == nil {
					t.Error("add_verb ran after its permission was revoked")
				}
			},
		},
		{
			name: "set_verb_args_verb_write_bit",
			fn:   builtinSetVerbArgs,
			args: []types.Value{types.NewObj(0), types.NewStr("look"), verbArgsArg("any", "none", "none")},
			revoke: func(t *testing.T, store *dbstore.Store) {
				if errCode := store.SetVerbInfo(0, "look", 0, dbstore.VerbRead|dbstore.VerbExecute, []string{"look"}); errCode != types.E_NONE {
					t.Fatalf("revoke verb write bit: %v", errCode)
				}
			},
			check: func(t *testing.T, store *dbstore.Store) {
				verb, err := store.DirectTxn().FindVerbOnObject(0, "look")
				if err != nil || verb.ArgSpec.This != "none" {
					t.Errorf("set_verb_args ran after its permission was revoked: %+v, %v", verb, err)
				}
			},
		},
		{
			name: "set_verb_info_verb_write_bit",
			fn:   builtinSetVerbInfo,
			args: []types.Value{types.NewObj(0), types.NewStr("look"), verbInfoArg(0, "renamed")},
			revoke: func(t *testing.T, store *dbstore.Store) {
				if errCode := store.SetVerbInfo(0, "look", 0, dbstore.VerbRead|dbstore.VerbExecute, []string{"look"}); errCode != types.E_NONE {
					t.Fatalf("revoke verb write bit: %v", errCode)
				}
			},
			check: func(t *testing.T, store *dbstore.Store) {
				verb, err := store.DirectTxn().FindVerbOnObject(0, "look")
				if err != nil {
					t.Errorf("set_verb_info ran after its permission was revoked: %+v, %v", verb, err)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, store, crossings := coarseValidationContext(t)
			addTxnObject(t, store, 3, 0, dbstore.FlagWrite)
			if errCode := store.SetVerbInfo(0, "look", 0, dbstore.VerbRead|dbstore.VerbWrite|dbstore.VerbExecute, []string{"look"}); errCode != types.E_NONE {
				t.Fatal(errCode)
			}
			ctx.StoreTxn.Release()
			ctx.StoreTxn = store.BeginSnapshot(0)
			defer func() { ctx.StoreTxn.Release() }()
			if result := tc.fn(ctx, tc.args); result.IsError() {
				t.Fatalf("result = %+v, want success", result)
			}
			if *crossings != 0 || ctx.LiveStoreMutated {
				t.Fatalf("crossings = %d, live mutated = %v, want a staged edit", *crossings, ctx.LiveStoreMutated)
			}
			tc.revoke(t, store)
			if errCode := ctx.StoreTxn.Commit(); errCode == types.E_NONE || !ctx.StoreTxn.ValidationFailed() {
				t.Fatalf("commit = %s, want a validation loss", errCode)
			}
			tc.check(t, store)

			ctx.StoreTxn.Release()
			ctx.StoreTxn = store.BeginSnapshot(0)
			if result := tc.fn(ctx, tc.args); result.Flow != types.FlowException || result.Error != types.E_PERM {
				t.Fatalf("fresh attempt returned %+v, want E_PERM", result)
			}
		})
	}
}
