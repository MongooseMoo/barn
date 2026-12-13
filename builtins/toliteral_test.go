package builtins

import (
	"math"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestTostrMixedValuesAndByteLimit(t *testing.T) {
	ctx := newTestExecution()
	negativeNaN := math.Copysign(math.NaN(), -1)
	args := []types.Value{
		types.NewStr("é|"), types.NewInt(math.MinInt64), types.NewStr("|"),
		types.NewFloat(math.Copysign(0, -1)), types.NewStr("|"), types.NewObj(math.MaxInt64),
		types.NewStr("|"), types.NewFloat(math.Inf(1)), types.NewStr("|"), types.NewFloat(negativeNaN),
		types.NewStr("|"), types.NewFloat(1.2345678901234567),
	}
	const want = "é|-9223372036854775808|-0.0|#9223372036854775807|inf.0|-nan.0|1.23456789012346"
	options := &task.PendingServerOptions{MaxStringConcat: len(want), MaxConcatCatchable: true}
	ctx.PendingEffects = []task.PendingEffect{{Kind: task.PendingEffectServerOptions, ServerOptions: options}}
	if result := builtinTostr(ctx, args); !result.IsNormal() || result.Val.Str() != want {
		t.Fatalf("tostr at exact limit = %+v, want %q", result, want)
	}
	options.MaxStringConcat--
	if result := builtinTostr(ctx, args); result.Error != types.E_QUOTA {
		t.Fatalf("tostr over byte limit = %+v, want E_QUOTA", result)
	}
	literal := PublicLiteral(types.NewList(args[3:8]))
	const wantLiteral = `{-0.0, "|", #9223372036854775807, "|", inf.0}`
	if literal != wantLiteral {
		t.Fatalf("public literal = %q, want %q", literal, wantLiteral)
	}
}

func TestPublicLiteralPrefixAcrossEscapedBytes(t *testing.T) {
	value := types.NewStr("é\"\\\\\x00\xff\"end")
	want := `"é\"\\\\` + "\x00\xff" + `\"end"`
	for limit := 0; limit <= len(want)+1; limit++ {
		if got := value.PublicLiteralPrefix(limit); got != want[:min(limit, len(want))] {
			t.Fatalf("literal prefix at %d bytes = %q, want %q", limit, got, want[:min(limit, len(want))])
		}
	}
}

func tostrNumericArguments() []types.Value {
	args := make([]types.Value, 0, 96)
	for i := range 32 {
		args = append(args, types.NewInt(1234567+int64(i)), types.NewFloat(1.25+float64(i)), types.NewObj(types.ObjID(i-1)))
	}
	return args
}

func TestTostrDoesNotAllocatePerNumber(t *testing.T) {
	ctx := newTestExecution()
	args := tostrNumericArguments()
	allocs := testing.AllocsPerRun(20, func() {
		if result := builtinTostr(ctx, args); !result.IsNormal() || result.Val.Type() != types.TYPE_STR {
			t.Fatalf("tostr failed: %+v", result)
		}
	})
	if allocs > float64(len(args))/2 {
		t.Fatalf("%.0f allocations for %d numeric arguments, want at most half as many", allocs, len(args))
	}
}

func BenchmarkTostrMixedNumbers(b *testing.B) {
	ctx := newTestExecution()
	args := tostrNumericArguments()
	b.ReportAllocs()
	for b.Loop() {
		builtinTostr(ctx, args)
	}
}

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
