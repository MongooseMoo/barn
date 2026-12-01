package builtins

import (
	"testing"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestBuiltinOutputQuotaRespectsCatchableOption(t *testing.T) {
	key := types.NewInt(1)
	word := types.NewStr("hello")
	encoding := types.NewStr("utf-8")
	mapping := types.NewMap([][2]types.Value{{key, word}, {types.NewInt(2), word}})
	for _, test := range []struct {
		name    string
		builtin string
		args    []types.Value
	}{
		{"encode chars", "encode_chars", []types.Value{word, encoding}},
		{"decode chars", "decode_chars", []types.Value{word, encoding}},
		{"graphemes", "graphemes", []types.Value{word}},
		{"delete key", "mapdelete", []types.Value{mapping, key}},
		{"delete key list", "mapdelete", []types.Value{mapping, types.NewList([]types.Value{key})}},
		{"merge maps", "mapmerge", []types.Value{mapping, mapping}},
		{"implode", "implode", []types.Value{types.NewList([]types.Value{word})}},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := newTestExecution()
			limits := &task.PendingServerOptions{
				MaxStringConcat: 4, MaxListValueBytes: 4, MaxMapValueBytes: 4,
				MaxConcatCatchable: true,
			}
			ctx.PendingEffects = []task.PendingEffect{{Kind: task.PendingEffectServerOptions, ServerOptions: limits}}
			assertQuota(t, test.builtin, admitTestBuiltin(test.builtin, ctx, test.args))
			limits.MaxConcatCatchable = false
			if result := admitTestBuiltin(test.builtin, ctx, test.args); result.Reason != types.ExceptionReasonSecondsBudget {
				t.Fatalf("noncatchable quota: %+v, want seconds-budget abort", result)
			}
		})
	}
}
