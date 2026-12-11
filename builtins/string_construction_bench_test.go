package builtins

import (
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestStringConstructionUsesPendingQuota(t *testing.T) {
	for _, tc := range []struct {
		name string
		call func(*Execution, []types.Value) types.Result
		args []types.Value
		want string
	}{
		{"implode", builtinImplode, []types.Value{types.NewList([]types.Value{types.NewStr("été"), types.NewStr("猫")}), types.NewStr("·")}, "été·猫"},
		{"tostr", builtinTostr, []types.Value{types.NewStr("é"), types.NewObj(-1), types.NewBool(true), types.NewFloat(2.5)}, "é#-1true2.5"},
		{"encode_binary", builtinEncodeBinary, []types.Value{types.NewList([]types.Value{types.NewStr("é~"), types.NewSingletonList(types.NewInt(31))}), types.NewInt(126)}, "~C3~A9~7E~1F~7E"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, limit := range []struct {
				bytes int
				catch bool
				error types.ErrorCode
			}{
				{len(tc.want), true, types.E_NONE},
				{len(tc.want) - 1, true, types.E_QUOTA},
				{len(tc.want) - 1, false, types.E_MAXREC},
			} {
				ctx := newTestExecution()
				ctx.PendingEffects = []task.PendingEffect{{
					Kind:          task.PendingEffectServerOptions,
					ServerOptions: &task.PendingServerOptions{MaxStringConcat: limit.bytes, MaxConcatCatchable: limit.catch},
				}}
				got := tc.call(ctx, tc.args)
				if limit.error == types.E_NONE {
					if got.Flow != types.FlowNormal || got.Val.Str() != tc.want {
						t.Fatalf("exact %d-byte result = %+v, want %q", limit.bytes, got, tc.want)
					}
				} else if got.Flow != types.FlowException || got.Error != limit.error || (!limit.catch && got.Reason != types.ExceptionReasonSecondsBudget) {
					t.Fatalf("past %d-byte limit (catchable %t) = %+v, want %v", limit.bytes, limit.catch, got, limit.error)
				}
			}
		})
	}
}

func TestStringConstructionValidatesAfterQuota(t *testing.T) {
	ctx := newTestExecution()
	ctx.PendingEffects = []task.PendingEffect{{
		Kind:          task.PendingEffectServerOptions,
		ServerOptions: &task.PendingServerOptions{MaxStringConcat: 2, MaxConcatCatchable: true},
	}}
	text := types.NewStr("abc")
	list := types.NewList([]types.Value{text, types.NewInt(256)})
	if got := builtinImplode(ctx, []types.Value{list}); got.Flow != types.FlowException || got.Error != types.E_TYPE {
		t.Fatalf("implode = %+v, want E_TYPE", got)
	}
	if got := builtinEncodeBinary(ctx, []types.Value{list}); got.Flow != types.FlowException || got.Error != types.E_INVARG {
		t.Fatalf("encode_binary = %+v, want E_INVARG", got)
	}
}

func BenchmarkStringConstruction(b *testing.B) {
	text := types.NewStr(strings.Repeat("café ~ ", 16))
	parts := make([]types.Value, 64)
	for i := range parts {
		parts[i] = text
	}
	for _, tc := range []struct {
		name string
		call func(*Execution, []types.Value) types.Result
		args []types.Value
	}{
		{"implode", builtinImplode, []types.Value{types.NewList(parts), types.NewStr(" / ")}},
		{"tostr", builtinTostr, parts},
		{"encode_binary", builtinEncodeBinary, []types.Value{types.NewList(parts)}},
		{"parse_ansi", builtinParseAnsi, []types.Value{types.NewStr(strings.Repeat("[red]Hello [BOLD]world[normal] [other] ", 16))}},
		{"remove_ansi", builtinRemoveAnsi, []types.Value{types.NewStr(strings.Repeat("[RED]Hello [bold]world[normal] [other] ", 16))}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			ctx := newTestExecution()
			b.ReportAllocs()
			for b.Loop() {
				tc.call(ctx, tc.args)
			}
		})
		if tc.name == "parse_ansi" || tc.name == "remove_ansi" {
			continue
		}
		b.Run(tc.name+"/quota", func(b *testing.B) {
			ctx := newTestExecution()
			ctx.PendingEffects = []task.PendingEffect{{
				Kind:          task.PendingEffectServerOptions,
				ServerOptions: &task.PendingServerOptions{MaxStringConcat: 128, MaxConcatCatchable: true},
			}}
			b.ReportAllocs()
			for b.Loop() {
				tc.call(ctx, tc.args)
			}
		})
	}
}
