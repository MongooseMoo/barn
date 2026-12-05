package builtins

import (
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestToliteralUsesPendingStringQuota(t *testing.T) {
	input := types.NewSingletonList(types.NewMap([][2]types.Value{
		{types.NewInt(1), types.NewStr("é\t\"\\")},
	}))
	wantLiteral := "{[1 -> \"é\t\\\"\\\\\"]}"
	for _, tc := range []struct {
		name      string
		limit     int
		catchable bool
		wantError types.ErrorCode
	}{
		{"exact fit", len(wantLiteral), false, types.E_NONE},
		{"catchable", len(wantLiteral) - 1, true, types.E_QUOTA},
		{"uncatchable", len(wantLiteral) - 1, false, types.E_MAXREC},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := newTestExecution()
			ctx.PendingEffects = []task.PendingEffect{{
				Kind: task.PendingEffectServerOptions,
				ServerOptions: &task.PendingServerOptions{
					MaxStringConcat:    tc.limit,
					MaxConcatCatchable: tc.catchable,
				},
			}}
			result := admitTestBuiltin("toliteral", ctx, []types.Value{input})
			if tc.wantError == types.E_NONE {
				if result.Flow != types.FlowNormal || result.Val.Str() != wantLiteral {
					t.Fatalf("toliteral = %+v, want %q", result, wantLiteral)
				}
				return
			}
			if result.Flow != types.FlowException || result.Error != tc.wantError {
				t.Fatalf("toliteral = %+v, want %v", result, tc.wantError)
			}
			if !tc.catchable && result.Reason != types.ExceptionReasonSecondsBudget {
				t.Fatalf("toliteral exception reason = %v, want seconds budget", result.Reason)
			}
		})
	}
}

func BenchmarkToliteral(b *testing.B) {
	entry := types.NewList([]types.Value{types.NewInt(1234), types.NewObj(43), types.NewStr(`a"b\c`)})
	nested := types.NewMap([][2]types.Value{
		{types.NewStr("first"), entry},
		{types.NewStr("second"), types.NewList([]types.Value{entry, entry, types.NewFloat(2.5)})},
	})
	entries := make([]types.Value, 200)
	for i := range entries {
		entries[i] = entry
	}
	for _, tc := range []struct {
		name  string
		value types.Value
		limit int
	}{
		{"nested_map", nested, 1_000_000},
		{"list_200", types.NewList(entries), 1_000_000},
		{"over_quota", types.NewList([]types.Value{types.NewStr(strings.Repeat(`a"`, 4096))}), 1_000},
	} {
		b.Run(tc.name, func(b *testing.B) {
			ctx := newTestExecution()
			ctx.PendingEffects = []task.PendingEffect{{
				Kind: task.PendingEffectServerOptions,
				ServerOptions: &task.PendingServerOptions{
					MaxStringConcat:    tc.limit,
					MaxConcatCatchable: true,
				},
			}}
			args := []types.Value{tc.value}
			result := builtinToliteral(ctx, args)
			if wantQuota := tc.name == "over_quota"; (result.Error == types.E_QUOTA) != wantQuota {
				b.Fatalf("Unexpected toliteral result: %+v", result)
			}
			b.ReportAllocs()
			for b.Loop() {
				builtinToliteral(ctx, args)
			}
		})
	}
}
