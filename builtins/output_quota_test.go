package builtins

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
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

func TestTranslationAndASTResultQuotas(t *testing.T) {
	ctx, store := newReviewCtx(t)
	obj := mustCreate(t, store, []types.ObjID{types.ObjNothing}, 0)
	mustAddVerb(t, store, obj, "sample", 0, dbstore.VerbRead)
	if err := store.DirectTxn().SetVerbCode(obj, "sample", []string{"return 1;"}); err != types.E_NONE {
		t.Fatal(err)
	}
	source := types.NewList([]types.Value{types.NewStr("return 1;")})
	tree := admitTestBuiltin("parse_ast", ctx, []types.Value{source})
	if tree.IsError() {
		t.Fatal(tree)
	}
	cases := []struct {
		name    string
		builtin string
		args    []types.Value
		want    types.Value
		limits  task.PendingServerOptions
	}{
		{"translate", "strtr", strArgs("a!", "a", "é"), types.NewStr("é!"), task.PendingServerOptions{MaxStringConcat: 2}},
		{"encode", "url_encode", strArgs("a +"), types.NewStr("a%20%2B"), task.PendingServerOptions{MaxStringConcat: 6}},
		{"parse list", "parse_ast", []types.Value{source}, tree.Val, task.PendingServerOptions{MaxListValueBytes: ValueBytes(tree.Val) - 1}},
		{"parse map", "parse_ast", []types.Value{source}, tree.Val, task.PendingServerOptions{MaxMapValueBytes: ValueBytes(tree.Val.Get(1)) - 1}},
		{"read verb", "verb_ast", []types.Value{types.NewObj(obj), types.NewStr("sample")}, tree.Val, task.PendingServerOptions{MaxListValueBytes: ValueBytes(tree.Val) - 1}},
		{"unparse list", "unparse_ast", []types.Value{tree.Val}, source, task.PendingServerOptions{MaxListValueBytes: ValueBytes(source) - 1}},
		{"unparse string", "unparse_ast", []types.Value{tree.Val}, source, task.PendingServerOptions{MaxStringConcat: 8}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			limits := test.limits
			limits.MaxConcatCatchable = true
			ctx.PendingEffects = []task.PendingEffect{{Kind: task.PendingEffectServerOptions, ServerOptions: &limits}}
			assertQuota(t, test.builtin, admitTestBuiltin(test.builtin, ctx, test.args))
			limits.MaxConcatCatchable = false
			if result := admitTestBuiltin(test.builtin, ctx, test.args); result.Reason != types.ExceptionReasonSecondsBudget {
				t.Fatalf("noncatchable quota = %+v, want seconds-budget abort", result)
			}
			if limits.MaxStringConcat > 0 {
				limits.MaxStringConcat++
			}
			if limits.MaxListValueBytes > 0 {
				limits.MaxListValueBytes++
			}
			if limits.MaxMapValueBytes > 0 {
				limits.MaxMapValueBytes++
			}
			if result := admitTestBuiltin(test.builtin, ctx, test.args); result.IsError() || !result.Val.Equal(test.want) {
				t.Fatalf("exact limit result = %+v, want %v", result, test.want)
			}
		})
	}
	ctx.PendingEffects = nil
	if result := admitTestBuiltin("url_encode", ctx, strArgs("a b", 1)); result.Error != types.E_ARGS {
		t.Fatalf("second url_encode argument = %+v, want E_ARGS", result)
	}
}
