package builtins

import (
	"fmt"
	"io"
	"os"
	"testing"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestSetMembershipUsesFirstEqualValue(t *testing.T) {
	ctx := newTestExecution()
	ctx.RuntimeOptions.PromoteNumbers = true
	items := []types.Value{
		types.NewFloat(2), types.NewStr("A"), types.NewBool(true),
		types.NewStr("a"), types.NewInt(2), types.NewList2(types.NewInt(1), types.NewInt(3)),
	}
	list := types.NewList(items)
	for _, needle := range append(items, types.NewInt(1), types.NewInt(9), types.NewFloat(3)) {
		args := []types.Value{list, needle}
		wantAdd, wantRemove := list.Append(needle), list
		for i, item := range items {
			if item.Equal(needle) {
				wantAdd, wantRemove = list, list.DeleteAt(i+1)
				break
			}
		}
		if got := builtinSetadd(ctx, args); !got.IsNormal() || got.Val.String() != wantAdd.String() {
			t.Errorf("setadd %v = %+v, want %v", needle, got, wantAdd)
		}
		if got := builtinSetremove(ctx, args); !got.IsNormal() || got.Val.String() != wantRemove.String() {
			t.Errorf("setremove %v = %+v, want %v", needle, got, wantRemove)
		}
	}
}

func TestSliceInvalidElementDoesNotWriteToStdout(t *testing.T) {
	originalStdout := os.Stdout
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = writer
	t.Cleanup(func() {
		os.Stdout = originalStdout
		reader.Close()
		writer.Close()
	})

	result := admitTestBuiltin("slice", newTestExecution(), []types.Value{
		types.NewList([]types.Value{types.NewInt(1)}),
	})
	os.Stdout = originalStdout
	if err := writer.Close(); err != nil {
		t.Fatalf("close stdout capture: %v", err)
	}
	output, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read stdout capture: %v", err)
	}

	if !result.IsError() || result.Error != types.E_INVARG {
		t.Fatalf("slice({1}) = %#v, want E_INVARG", result)
	}
	if len(output) != 0 {
		t.Fatalf("slice({1}) wrote to stdout: %q", output)
	}
}

// TestIsMemberPromoteNumbers: Toast mongoose branch (PROMOTE_NUMBERS on),
// verified live 2026-07-01: is_member(1, {1.0}) and is_member(1.0, {1}) => 1.
// Strict Toast master: both => 0.
func TestIsMemberPromoteNumbers(t *testing.T) {
	strict := newTestExecution()
	promote := newTestExecution()
	promote.RuntimeOptions.PromoteNumbers = true

	lst := types.NewList([]types.Value{types.NewFloat(1.0)})
	if got := admitTestBuiltin("is_member", strict, []types.Value{types.NewInt(1), lst}); got.Val.Int() != 0 {
		t.Fatalf("strict is_member(1, {1.0}) = %v, want 0", got.Val)
	}
	if got := admitTestBuiltin("is_member", promote, []types.Value{types.NewInt(1), lst}); got.Val.Int() != 1 {
		t.Fatalf("promote is_member(1, {1.0}) = %v, want 1", got.Val)
	}
	intList := types.NewList([]types.Value{types.NewInt(1)})
	if got := admitTestBuiltin("is_member", promote, []types.Value{types.NewFloat(1.0), intList}); got.Val.Int() != 1 {
		t.Fatalf("promote is_member(1.0, {1}) = %v, want 1", got.Val)
	}
	m := types.NewMap([][2]types.Value{{types.NewStr("a"), types.NewFloat(1.0)}})
	if got := admitTestBuiltin("is_member", promote, []types.Value{types.NewInt(1), m}); got.Val.Int() != 1 {
		t.Fatalf("promote is_member(1, [\"a\"->1.0]) = %v, want 1", got.Val)
	}
	if got := admitTestBuiltin("is_member", strict, []types.Value{types.NewInt(1), m}); got.Val.Int() != 0 {
		t.Fatalf("strict is_member(1, [\"a\"->1.0]) = %v, want 0", got.Val)
	}
}

func TestListappendClampsExplicitPosition(t *testing.T) {
	ctx := newTestExecution()
	list := types.NewList([]types.Value{types.NewInt(1), types.NewInt(2)})
	tests := []struct {
		position int64
		want     []int64
	}{
		{position: -5, want: []int64{3, 1, 2}},
		{position: 0, want: []int64{3, 1, 2}},
		{position: 1, want: []int64{1, 3, 2}},
		{position: 2, want: []int64{1, 2, 3}},
		{position: 3, want: []int64{1, 2, 3}},
		{position: 99, want: []int64{1, 2, 3}},
	}

	for _, tc := range tests {
		t.Run(fmt.Sprintf("position_%d", tc.position), func(t *testing.T) {
			result := admitTestBuiltin("listappend", ctx, []types.Value{
				list,
				types.NewInt(3),
				types.NewInt(tc.position),
			})
			if result.Flow != types.FlowNormal {
				t.Fatalf("listappend position %d flow = %v error = %v, want normal", tc.position, result.Flow, result.Error)
			}
			got := result.Val.Elements()
			if len(got) != len(tc.want) {
				t.Fatalf("listappend position %d length = %d, want %d", tc.position, len(got), len(tc.want))
			}
			for i, want := range tc.want {
				if got[i].Type() != types.TYPE_INT || got[i].Int() != want {
					t.Fatalf("listappend position %d element %d = %v, want %d", tc.position, i+1, got[i], want)
				}
			}
		})
	}
}

func TestSetaddUsesPendingListValueByteLimit(t *testing.T) {
	ctx := newTestExecution()
	list := types.NewList([]types.Value{types.NewInt(1)})
	value := types.NewInt(2)
	limit := ValueBytes(list.Append(value)) - 1 // Toast refuses only more bytes than the limit
	ctx.PendingEffects = []task.PendingEffect{{
		Kind: task.PendingEffectServerOptions,
		ServerOptions: &task.PendingServerOptions{
			MaxListValueBytes:  limit,
			MaxConcatCatchable: true,
		},
	}}

	result := admitTestBuiltin("setadd", ctx, []types.Value{list, value})
	if result.Flow != types.FlowException || result.Error != types.E_QUOTA {
		t.Fatalf("setadd over pending byte limit = flow %v error %v value %v, want E_QUOTA", result.Flow, result.Error, result.Val)
	}
}

func TestListinsertUsesPendingListValueByteLimit(t *testing.T) {
	ctx := newTestExecution()
	list := types.NewList([]types.Value{types.NewInt(1)})
	value := types.NewInt(2)
	limit := ValueBytes(list.InsertAt(1, value)) - 1 // Toast refuses only more bytes than the limit
	ctx.PendingEffects = []task.PendingEffect{{
		Kind: task.PendingEffectServerOptions,
		ServerOptions: &task.PendingServerOptions{
			MaxListValueBytes:  limit,
			MaxConcatCatchable: true,
		},
	}}

	result := admitTestBuiltin("listinsert", ctx, []types.Value{list, value})
	if result.Flow != types.FlowException || result.Error != types.E_QUOTA {
		t.Fatalf("listinsert over pending byte limit = flow %v error %v value %v, want E_QUOTA", result.Flow, result.Error, result.Val)
	}
}

func TestListappendUsesPendingListValueByteLimit(t *testing.T) {
	ctx := newTestExecution()
	list := types.NewList([]types.Value{types.NewInt(1)})
	value := types.NewInt(2)
	limit := ValueBytes(list.InsertAt(list.Len()+1, value)) - 1 // Toast refuses only more bytes than the limit
	ctx.PendingEffects = []task.PendingEffect{{
		Kind: task.PendingEffectServerOptions,
		ServerOptions: &task.PendingServerOptions{
			MaxListValueBytes:  limit,
			MaxConcatCatchable: true,
		},
	}}

	result := admitTestBuiltin("listappend", ctx, []types.Value{list, value})
	if result.Flow != types.FlowException || result.Error != types.E_QUOTA {
		t.Fatalf("listappend over pending byte limit = flow %v error %v value %v, want E_QUOTA", result.Flow, result.Error, result.Val)
	}
}

func TestListsetUsesPendingListValueByteLimit(t *testing.T) {
	ctx := newTestExecution()
	list := types.NewList([]types.Value{types.NewInt(1)})
	value := types.NewList([]types.Value{types.NewInt(2)})
	limit := ValueBytes(list.Set(1, value)) - 1 // Toast refuses only more bytes than the limit
	ctx.PendingEffects = []task.PendingEffect{{
		Kind: task.PendingEffectServerOptions,
		ServerOptions: &task.PendingServerOptions{
			MaxListValueBytes:  limit,
			MaxConcatCatchable: true,
		},
	}}

	result := admitTestBuiltin("listset", ctx, []types.Value{list, value, types.NewInt(1)})
	if result.Flow != types.FlowException || result.Error != types.E_QUOTA {
		t.Fatalf("listset over pending byte limit = flow %v error %v value %v, want E_QUOTA", result.Flow, result.Error, result.Val)
	}
}
