package builtins

import (
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"strings"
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
			if types.PromotedEqual(needle, item, types.Value.Equal) {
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

func TestListsetIndexedLimitAndEquality(t *testing.T) {
	list := types.NewList(make([]types.Value, 128)).Set(128, types.NewInt(1))
	for _, delta := range []int{0, -1} {
		ctx := newTestExecution()
		ctx.PendingEffects = []task.PendingEffect{{
			Kind: task.PendingEffectServerOptions,
			ServerOptions: &task.PendingServerOptions{
				MaxListValueBytes: ValueBytes(list) + delta, MaxConcatCatchable: true,
			},
		}}
		// Call the body directly to isolate the result limit from the
		// separate, larger argument list checked at dispatch.
		for _, n := range []int64{1, 2} {
			result := builtinListset(ctx, []types.Value{list, types.NewInt(n), types.NewInt(1<<32 + 128)})
			if delta == 0 {
				if result.Flow != types.FlowNormal || result.Val.Get(128) != types.NewInt(n) {
					t.Fatalf("exact quota: %+v", result)
				}
			} else if result.Flow != types.FlowException || result.Error != types.E_QUOTA {
				t.Fatalf("over quota: %+v", result)
			}
		}
	}
	nan := list.Set(128, types.NewFloat(math.NaN()))
	if !strictEqual(list, list) || !list.Equal(list) || strictEqual(nan, nan) || nan.Equal(nan) {
		t.Fatal("a changed list inherited a self-equality proof")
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

// TestEqualPromoteNumbers: Mongoose ToastStunt bf_equal (list.cc) calls
// equality(a, b, 1), which compares a mixed int/float pair as doubles at any
// depth (issue #2248). Mongoose production live eval:
// {equal(1, 1.0), equal(true, 1), equal({1}, {1.0}), equal(["k" -> {1}], ["k" -> {1.0}])} => {1, 1, 1, 1}.
func TestEqualPromoteNumbers(t *testing.T) {
	strict := newTestExecution()
	promote := newTestExecution()
	promote.RuntimeOptions.PromoteNumbers = true
	one, oneF := types.NewInt(1), types.NewFloat(1)
	list := func(v ...types.Value) types.Value { return types.NewList(v) }
	kmap := func(v types.Value) types.Value { return types.NewMap([][2]types.Value{{types.NewStr("k"), v}}) }
	tests := []struct {
		name          string
		a, b          types.Value
		strictWant    int64
		promotingWant int64
	}{
		{"int float", one, oneF, 0, 1},
		{"bool int", types.NewBool(true), one, 1, 1},
		{"list", list(one), list(oneF), 0, 1},
		{"map value", kmap(list(one)), kmap(list(oneF)), 0, 1},
		{"map key", types.NewMap([][2]types.Value{{one, types.NewStr("x")}}), types.NewMap([][2]types.Value{{oneF, types.NewStr("x")}}), 0, 1},
		{"unequal number", list(one), list(types.NewFloat(1.5)), 0, 0},
		{"case still matters", list(one, types.NewStr("Ab")), list(oneF, types.NewStr("ab")), 0, 0},
	}
	for _, test := range tests {
		for _, mode := range []struct {
			ctx  *Execution
			want int64
		}{{strict, test.strictWant}, {promote, test.promotingWant}} {
			got := admitTestBuiltin("equal", mode.ctx, []types.Value{test.a, test.b})
			if !got.IsNormal() || got.Val.Int() != mode.want {
				t.Errorf("%s promote=%v: equal(%v, %v) = %+v, want %d", test.name, mode.ctx.RuntimeOptions.PromoteNumbers, test.a, test.b, got, mode.want)
			}
		}
	}
}

// TestSetMembershipPromoteNumbers: Mongoose ToastStunt setadd/setremove
// (list.cc) find the value with ismember(value, list, 0), which uses
// equality() and so compares a mixed int/float pair as doubles (issue #2248).
func TestSetMembershipPromoteNumbers(t *testing.T) {
	promote := newTestExecution()
	promote.RuntimeOptions.PromoteNumbers = true
	floats := types.NewList([]types.Value{types.NewFloat(1), types.NewList([]types.Value{types.NewFloat(2)})})
	if got := admitTestBuiltin("setadd", promote, []types.Value{floats, types.NewInt(1)}); !got.IsNormal() || got.Val.String() != floats.String() {
		t.Errorf("setadd({1.0, {2.0}}, 1) = %+v, want %v", got, floats)
	}
	nested := types.NewList([]types.Value{types.NewInt(2)})
	if got := admitTestBuiltin("setremove", promote, []types.Value{floats, nested}); !got.IsNormal() || got.Val.String() != "{1.0}" {
		t.Errorf("setremove({1.0, {2.0}}, {2}) = %+v, want {1.0}", got)
	}
	if got := admitTestBuiltin("is_member", promote, []types.Value{nested, floats}); !got.IsNormal() || got.Val.Int() != 2 {
		t.Errorf("is_member({2}, {1.0, {2.0}}) = %+v, want 2", got)
	}
	if got := admitTestBuiltin("all_members", promote, []types.Value{types.NewInt(1), types.NewList([]types.Value{types.NewFloat(1), types.NewInt(2), types.NewInt(1)})}); !got.IsNormal() || got.Val.String() != "{1, 3}" {
		t.Errorf("all_members(1, {1.0, 2, 1}) = %+v, want {1, 3}", got)
	}
	strict := newTestExecution()
	if got := admitTestBuiltin("setadd", strict, []types.Value{floats, types.NewInt(1)}); !got.IsNormal() || got.Val.Len() != 3 {
		t.Errorf("strict setadd({1.0, {2.0}}, 1) = %+v, want three elements", got)
	}
}

// Toast keeps a list index in a C int, so only its low 32 bits count.
func TestListEditIndexUsesLow32Bits(t *testing.T) {
	ints := func(ns ...int64) types.Value {
		values := make([]types.Value, len(ns))
		for i, n := range ns {
			values[i] = types.NewInt(n)
		}
		return types.NewList(values)
	}
	for _, tc := range []struct {
		builtin string
		index   int64
		want    string
	}{
		{"listappend", 1 << 32, "{9, 1, 2}"},
		{"listappend", 1<<32 - 1, "{9, 1, 2}"},
		{"listappend", 1<<32 + 1, "{1, 9, 2}"},
		{"listappend", math.MaxInt32, "{9, 1, 2}"},
		{"listappend", math.MaxInt32 - 1, "{1, 2, 9}"},
		{"listappend", math.MinInt32, "{9, 1, 2}"},
		{"listappend", math.MaxInt64, "{9, 1, 2}"},
		{"listappend", -math.MaxInt64, "{1, 9, 2}"},
		{"listinsert", 1<<32 + 1, "{9, 1, 2}"},
		{"listinsert", 1<<32 + 2, "{1, 9, 2}"},
		{"listinsert", 1 << 31, "{9, 1, 2}"},
		{"listinsert", math.MaxInt32, "{1, 2, 9}"},
		{"listinsert", 2 - 1<<32, "{1, 9, 2}"},
		{"listset", 1<<32 + 1, "{9, 2}"},
		{"listset", 2 - 1<<32, "{1, 9}"},
		{"listset", 1 << 32, "E_RANGE"},
		{"listset", 1<<32 + 3, "E_RANGE"},
	} {
		result := admitTestBuiltin(tc.builtin, newTestExecution(), []types.Value{ints(1, 2), types.NewInt(9), types.NewInt(tc.index)})
		got := result.Val.String()
		if result.IsError() {
			got = types.NewErr(result.Error).String()
		}
		if got != tc.want {
			t.Errorf("%s({1, 2}, 9, %d) = %s, want %s", tc.builtin, tc.index, got, tc.want)
		}
	}
}

// Toast's sort() has no order for booleans: it keeps them as they are and
// says so in the server log.
func TestSortLogsValuesWithoutAnOrder(t *testing.T) {
	previous := slog.Default()
	t.Cleanup(func() { slog.SetDefault(previous) })
	for _, tc := range []struct {
		items []types.Value
		lines int
	}{
		{[]types.Value{types.NewBool(true), types.NewBool(false), types.NewBool(true)}, 1},
		{[]types.Value{types.NewBool(true)}, 0},
		{[]types.Value{types.NewInt(2), types.NewInt(1)}, 0},
	} {
		var log strings.Builder
		slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
		list := types.NewList(tc.items)
		got := sortCallback(list, types.Value{}, false, false, false)
		if tc.lines > 0 && !got.Equal(list) {
			t.Errorf("sort(%v) = %v, want it unchanged", list, got)
		}
		if n := strings.Count(log.String(), "Unknown type in sort compare: 14"); n != tc.lines {
			t.Errorf("sort(%v) logged %d lines, want %d:\n%s", list, n, tc.lines, log.String())
		}
	}
}
