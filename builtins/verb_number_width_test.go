package builtins

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// Toast takes a verb index as an unsigned int and a preposition number as an
// int (db_verbs.cc db_find_indexed_verb, db_match_prep), so only the low 32
// bits of either count.
func TestVerbNumbersUseLow32Bits(t *testing.T) {
	ctx := newTestExecution()
	setProgrammerWizard(ctx.Context, true)
	created := admitTestBuiltin("create", ctx, []types.Value{types.NewObj(types.ObjNothing)})
	if !created.IsNormal() {
		t.Fatalf("create = %v", created.Error)
	}
	o, str := created.Val, types.NewStr
	add := func(prep string) types.Result {
		return admitTestBuiltin("add_verb", ctx, []types.Value{o,
			types.NewList3(types.NewObj(ctx.Programmer), str("rwxd"), str("first")),
			types.NewList3(str("none"), str(prep), str("none"))})
	}
	for prep, want := range map[string]types.ErrorCode{
		"4294967297": types.E_NONE, "#4294967296": types.E_NONE, "99999999999999999999": types.E_INVARG,
		"4294967294": types.E_INVARG, "4294967295": types.E_INVARG, "4294967396": types.E_INVARG,
	} {
		if r := add(prep); r.Error != want {
			t.Errorf("add_verb with preposition %s = %v, want %v", prep, r.Error, want)
		}
	}
	for index, want := range map[int64]types.ErrorCode{
		1<<32 + 1: types.E_NONE, 1<<40 + 2: types.E_NONE, 1 << 32: types.E_VERBNF, 1<<32 + 9: types.E_VERBNF, -1: types.E_INVARG,
	} {
		for _, name := range []string{"verb_info", "verb_args", "verb_code"} {
			if r := admitTestBuiltin(name, ctx, []types.Value{o, types.NewInt(index)}); r.Error != want {
				t.Errorf("%s(o, %d) = %v, want %v", name, index, r.Error, want)
			}
		}
	}
	if r := admitTestBuiltin("delete_verb", ctx, []types.Value{o, types.NewInt(1<<32 + 2)}); !r.IsNormal() {
		t.Errorf("delete_verb = %v", r.Error)
	}
	if r := admitTestBuiltin("verbs", ctx, []types.Value{o}); r.Val.Len() != 1 {
		t.Errorf("verbs = %v, want one left", r.Val)
	}
}
