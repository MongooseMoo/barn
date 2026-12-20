package builtins

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func TestServerLogSeverityLeavesMessageIntact(t *testing.T) {
	for _, tc := range []struct {
		name  string
		arg   types.Value
		level string
		toast int
	}{
		{"default", types.None, "INFO", 0},
		{"info", types.NewInt(1), "INFO", 1},
		{"notice", types.NewInt(5), "INFO+2", 5},
		{"warning", types.NewInt(6), "WARN", 6},
		{"error", types.NewInt(7), "ERROR", 7},
		{"out of range", types.NewInt(8), "ERROR", 7},
		{"truthy", types.NewStr("fallback"), "ERROR", 7},
		{"falsey", types.NewEmptyList(), "INFO", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := newTestExecution()
			setProgrammerWizard(ctx.Context, true)
			var output bytes.Buffer
			ctx.Log = slog.New(slog.NewJSONHandler(&output, nil))
			args := []types.Value{types.NewStr("plain message")}
			if !tc.arg.IsNone() {
				args = append(args, tc.arg)
			}
			got := admitTestBuiltin("server_log", ctx, args)
			if !got.IsNormal() || !ctx.IrreversibleSideEffect {
				t.Fatalf("server_log = %+v, irreversible = %v", got, ctx.IrreversibleSideEffect)
			}
			var record struct {
				Level string `json:"level"`
				Msg   string `json:"msg"`
				Toast int    `json:"toast_level"`
			}
			if err := json.Unmarshal(output.Bytes(), &record); err != nil {
				t.Fatal(err)
			}
			if record.Level != tc.level || record.Msg != "plain message" || record.Toast != tc.toast {
				t.Errorf("server_log record = %+v, want severity %s/%d and the original message", record, tc.level, tc.toast)
			}
		})
	}
}

func TestCoverageEffectsCrossBoundaryBeforeMembershipChanges(t *testing.T) {
	ctx := newTestExecution()
	setProgrammerWizard(ctx.Context, true)
	ctx.TaskID = 17
	registry := ctx.Session.Coverage()
	for _, tc := range []struct {
		builtin string
		member  bool
	}{
		{"coverage_start", false},
		{"coverage_stop", true},
	} {
		ctx.IrreversibleSideEffect = false
		calls := 0
		ctx.BeforeIrreversibleEffect = func(name string) bool {
			calls++
			if name != tc.builtin || registry.Contains(ctx.TaskID) != tc.member {
				t.Errorf("boundary %s saw changed membership before %s", name, tc.builtin)
			}
			return calls == 1 // Refuse the first attempt before reaching the effect.
		}
		if got := admitTestBuiltin(tc.builtin, ctx, nil); got.Flow != types.FlowAbortAttempt ||
			registry.Contains(ctx.TaskID) != tc.member || ctx.IrreversibleSideEffect {
			t.Fatalf("refused %s = %+v, member = %t, irreversible = %t",
				tc.builtin, got, registry.Contains(ctx.TaskID), ctx.IrreversibleSideEffect)
		}
		if got := admitTestBuiltin(tc.builtin, ctx, nil); !got.IsNormal() || calls != 2 ||
			registry.Contains(ctx.TaskID) == tc.member || !ctx.IrreversibleSideEffect {
			t.Fatalf("successful %s = %+v, boundary calls = %d, member = %t, irreversible = %t",
				tc.builtin, got, calls, registry.Contains(ctx.TaskID), ctx.IrreversibleSideEffect)
		}
	}
}

func TestLoadServerOptionsDoesNotPublishStagedValuesAfterFailedCommit(t *testing.T) {
	store := dbstore.NewStore()
	root := dbstore.NewObjectBuilder(0)
	root.SetName("Root")
	root.SetOwner(0)
	root.SetFlags(dbstore.FlagRead | dbstore.FlagWrite | dbstore.FlagWizard)
	root.SetProperty("server_options", dbstore.NewProperty(types.NewObj(1), 0, dbstore.PropRead|dbstore.PropWrite, false, true))
	root.SetProperty("conflict_marker", dbstore.NewProperty(types.NewStr("old"), 0, dbstore.PropRead|dbstore.PropWrite, false, true))
	if err := store.Add(root.Build()); err != nil {
		t.Fatalf("store.Add root failed: %v", err)
	}
	options := dbstore.NewObjectBuilder(1)
	options.SetName("Server Options")
	options.SetOwner(0)
	options.SetFlags(dbstore.FlagRead | dbstore.FlagWrite | dbstore.FlagWizard)
	options.SetProperty("max_string_concat", dbstore.NewProperty(types.NewInt(3000), 0, dbstore.PropRead|dbstore.PropWrite, false, true))
	if err := store.Add(options.Build()); err != nil {
		t.Fatalf("store.Add options failed: %v", err)
	}

	ctx := newTestExecution()
	ctx.Session.LoadServerOptionsFromStore(store)
	ctx.Session.LoadProtectedBuiltinsFromStore(store)
	if got := ctx.Session.GetMaxStringConcat(); got != 3000 {
		t.Fatalf("initial max_string_concat cache = %d, want 3000", got)
	}
	if ctx.Session.IsProtectedBuiltin("create") {
		t.Fatalf("create should not start protected")
	}

	ctx.Store = store
	setProgrammerWizard(ctx.Context, true)
	ctx.StoreTxn = store.BeginSnapshot(0)
	if _, errCode := ctx.StoreTxn.PropertyValue(0, "conflict_marker"); errCode != types.E_NONE {
		t.Fatalf("PropertyValue conflict_marker failed: %s", errCode)
	}
	if errCode := ctx.StoreTxn.SetPropertyValue(1, "max_string_concat", types.NewInt(4000)); errCode != types.E_NONE {
		t.Fatalf("SetPropertyValue max_string_concat failed: %s", errCode)
	}
	if errCode := ctx.StoreTxn.DefineProperty(1, "protect_create", dbstore.NewProperty(types.NewInt(1), 0, dbstore.PropRead, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty protect_create failed: %s", errCode)
	}

	result := admitTestBuiltin("load_server_options", ctx, nil)
	if result.Flow != types.FlowNormal {
		t.Fatalf("load_server_options result = flow %v err %v, want return", result.Flow, result.Error)
	}

	if errCode := store.DirectTxn().SetPropertyValue(0, "conflict_marker", types.NewStr("live")); errCode != types.E_NONE {
		t.Fatalf("live SetPropertyValue conflict_marker failed: %s", errCode)
	}
	if errCode := ctx.StoreTxn.SetPropertyValue(0, "conflict_marker", types.NewStr("task")); errCode != types.E_NONE {
		t.Fatalf("txn SetPropertyValue conflict_marker failed: %s", errCode)
	}
	if errCode := ctx.StoreTxn.Commit(); errCode != types.E_INVARG {
		t.Fatalf("Commit = %s, want E_INVARG conflict", errCode)
	}

	if got := ctx.Session.GetMaxStringConcat(); got != 3000 {
		t.Fatalf("max_string_concat cache after failed commit = %d, want committed 3000", got)
	}
	if ctx.Session.IsProtectedBuiltin("create") {
		t.Fatalf("create protected flag leaked from failed transaction")
	}
}
