package builtins

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func TestNumberedSystemReceiverClassification(t *testing.T) {
	for _, test := range []struct {
		name     string
		lookup   types.ObjID
		receiver types.Value
		want     bool
	}{
		{"implicit system receiver", 0, types.None, true},
		{"implicit numbered receiver", 17, types.None, false},
		{"explicit system receiver", 0, types.NewObj(0), true},
		{"numbered receiver with a different lookup object", 0, types.NewObj(17), false},
		{"anonymous receiver", 0, types.NewAnon(17), false},
		{"string receiver", 0, types.NewStr("label"), false},
		{"integer receiver", 0, types.NewInt(42), false},
		{"list receiver", 0, types.NewList(nil), false},
		{"map receiver", 0, types.NewMap(nil), false},
		{"waif receiver", 0, types.NewWaif(17, 3), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := isNumberedSystemReceiver(test.lookup, test.receiver); got != test.want {
				t.Fatalf("system receiver classification = %v, want %v", got, test.want)
			}
		})
	}
}

func TestNewWaifReceiverTypes(t *testing.T) {
	store := dbstore.NewStore()
	const class types.ObjID = 17
	const owner types.ObjID = 3
	addTxnObject(t, store, class, owner)
	anon, code := store.DirectTxn().CreateObject(nil, owner, true)
	if code != types.E_NONE {
		t.Fatalf("create anonymous object: %v", code)
	}
	ctx := newTestExecution()
	ctx.Store = store
	ctx.Programmer = owner
	for _, test := range []struct {
		name     string
		lookup   types.ObjID
		receiver types.Value
		want     types.ErrorCode
	}{
		{"numbered class", class, types.None, types.E_NONE},
		{"numbered receiver", types.ObjNothing, types.NewObj(class), types.E_NONE},
		{"invalid numbered receiver", class, types.NewObj(71), types.E_INVIND},
		{"anonymous receiver", anon, types.NewAnon(anon), types.E_INVARG},
		{"invalid anonymous receiver", class, types.NewAnon(types.ObjNothing), types.E_INVIND},
		{"integer receiver", class, types.NewInt(42), types.E_INVIND},
		{"list receiver", class, types.NewList(nil), types.E_INVIND},
		{"waif receiver", class, types.NewWaif(class, owner), types.E_INVIND},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx.ThisObj, ctx.ThisValue = test.lookup, test.receiver
			got := builtinNewWaif(ctx, nil)
			if test.want != types.E_NONE {
				if !got.IsError() || got.Error != test.want {
					t.Fatalf("new_waif result = %+v, want %v", got, test.want)
				}
				return
			}
			if !got.IsNormal() || got.Val.Type() != types.TYPE_WAIF || got.Val.Class() != class || got.Val.Owner() != owner {
				t.Fatalf("new_waif result = %+v, want WAIF class #%d and owner #%d", got, class, owner)
			}
		})
	}
}
