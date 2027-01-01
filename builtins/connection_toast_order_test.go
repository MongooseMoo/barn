package builtins

import (
	"context"
	"errors"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestConnectionOptionsUseToastOrderAndIgnoreNameCase(t *testing.T) {
	ctx := ctxWithConnManager(&stubConnManager{conn: &stubConn{id: 7}})
	ctx.Programmer = 7
	target := types.NewObj(7)
	if result := admitTestBuiltin("set_connection_option", ctx, []types.Value{target, types.NewStr("Hold-INPUT"), types.NewInt(1)}); result.IsError() {
		t.Fatalf("set_connection_option = %+v", result)
	}
	if result := admitTestBuiltin("connection_options", ctx, []types.Value{target, types.NewStr("HOLD-input")}); !result.IsNormal() || !result.Val.Equal(types.NewInt(1)) {
		t.Errorf("hold-input = %+v, want 1", result)
	}
	result := admitTestBuiltin("connection_options", ctx, []types.Value{target})
	if !result.IsNormal() {
		t.Fatalf("connection_options = %+v", result)
	}
	want := []string{"binary", "flush-command", "hold-input", "disable-oob", "intrinsic-commands", "client-echo", "keep-alive"}
	if result.Val.Len() != len(want) {
		t.Fatalf("connection_options = %s", result.Val)
	}
	for i, name := range want {
		if got := result.Val.Get(i + 1).Get(1).Str(); got != name {
			t.Errorf("option %d = %q, want %q", i+1, got, name)
		}
	}
}

func TestListenReadsPathsBeforePermission(t *testing.T) {
	for _, test := range []struct {
		options [][2]types.Value
		code    types.ErrorCode
		message string
	}{
		{[][2]types.Value{{types.NewStr("certificate"), types.NewInt(1)}}, types.E_INVARG, "Certificate path should be a string"},
		{[][2]types.Value{{types.NewStr("KEY"), types.NewInt(1)}, {types.NewStr("certificate"), types.NewInt(1)}}, types.E_INVARG, "Private key path should be a string"},
		{[][2]types.Value{{types.NewStr("certificate"), types.NewStr("x")}}, types.E_PERM, "Permission denied"},
	} {
		ctx := ctxWithConnManager(&stubConnManager{})
		ctx.Programmer = 12
		result := admitTestBuiltin("listen", ctx, []types.Value{types.NewObj(0), types.NewInt(9999), types.NewMap(test.options)})
		if !result.IsError() || result.Error != test.code || result.ErrorMessage() != test.message {
			t.Errorf("listen(%v) = %+v, want %v %q", test.options, result, test.code, test.message)
		}
	}
}

func TestConnectionNameLookupOfGoneConnectionReturnsErrorMap(t *testing.T) {
	ctx := ctxWithConnManager(&stubConnManager{conn: &stubConn{id: 7}, lookup: func(context.Context) (string, error) {
		return "", errors.New("connection not found")
	}})
	ctx.Programmer = 7
	result := admitTestBuiltin("connection_name_lookup", ctx, []types.Value{types.NewObj(7)})
	want := errorMap(types.E_INVARG, "Invalid connection").Val
	if !result.IsNormal() || !result.Val.Equal(want) {
		t.Fatalf("connection_name_lookup = %+v, want %s", result, want)
	}
}
