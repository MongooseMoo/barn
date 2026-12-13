package builtins

import (
	"strconv"
	"testing"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestListTailInsertionReusesAvailableCapacity(t *testing.T) {
	for _, test := range []struct {
		name    string
		builtin string
		index   []types.Value
	}{
		{"default append", "listappend", nil},
		{"explicit append", "listappend", []types.Value{types.NewInt(9)}},
		{"clamped append", "listappend", []types.Value{types.NewInt(20)}},
		{"explicit insert", "listinsert", []types.Value{types.NewInt(10)}},
		{"clamped insert", "listinsert", []types.Value{types.NewInt(20)}},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := newTestExecution()
			elements := make([]types.Value, 8)
			for i := range elements {
				elements[i] = types.NewInt(0)
			}
			prefix := types.NewList(elements).Append(types.NewInt(1))
			prefixElements := prefix.Elements()
			if cap(prefixElements) <= len(prefixElements) {
				t.Fatal("test needs a prefix with spare capacity")
			}
			call := func(source, value types.Value) types.Result {
				args := append([]types.Value{source, value}, test.index...)
				return admitTestBuiltin(test.builtin, ctx, args)
			}

			waifList := types.NewSingletonList(types.NewWaif(1, 2))
			finalizable := call(prefix, waifList)
			if !finalizable.IsNormal() || !finalizable.Val.MayHoldFinalizable() ||
				finalizable.Val.Get(10) != waifList || &finalizable.Val.Elements()[0] == &prefixElements[0] {
				t.Fatalf("finalizable suffix must own its backing storage: %+v", finalizable)
			}

			added := types.NewInt(2)
			bytes := ValueBytes(prefix) + ValueBytes(added)
			ctx.PendingEffects = []task.PendingEffect{{
				Kind: task.PendingEffectServerOptions,
				ServerOptions: &task.PendingServerOptions{
					MaxListValueBytes:  bytes,
					MaxConcatCatchable: true,
				},
			}}
			result := call(prefix, added)
			if !result.IsNormal() || result.Val.Len() != 10 || result.Val.Get(10) != added ||
				ValueBytes(result.Val) != bytes || result.Val.MayHoldFinalizable() {
				t.Fatalf("append at the quota boundary = %+v, want a clean %d-byte list", result, bytes)
			}
			if &result.Val.Elements()[0] != &prefixElements[0] {
				t.Error("tail insertion copied a prefix with unclaimed spare capacity")
			}
			sibling := call(prefix, types.NewInt(3))
			if !sibling.IsNormal() || sibling.Val.Get(10).Int() != 3 ||
				result.Val.Get(10) != added || prefix.Len() != 9 || prefix.Get(9).Int() != 1 {
				t.Fatalf("branch changed an existing version: prefix %v, result %v, sibling %+v", prefix, result.Val, sibling)
			}
			if over := call(prefix, types.NewStr("over the limit")); over.Flow != types.FlowException || over.Error != types.E_QUOTA {
				t.Fatalf("append over quota = %+v, want E_QUOTA", over)
			}
		})
	}
}

func BenchmarkListTailInsertion(b *testing.B) {
	for _, builtin := range []string{"listappend", "listinsert"} {
		for _, count := range []int{256, 2048} {
			b.Run(builtin+"/"+strconv.Itoa(count), func(b *testing.B) {
				ctx := newTestExecution()
				id, _ := ctx.Registry.GetID(builtin)
				args := []types.Value{types.None, types.NewInt(1)}
				if builtin == "listinsert" {
					args = append(args, types.NewInt(int64(count+1)))
				}
				b.ReportAllocs()
				for b.Loop() {
					list := types.NewEmptyList()
					for range count {
						args[0] = list
						result := ctx.Session.CallByIDWithExecution(id, ctx, args)
						if !result.IsNormal() {
							b.Fatalf("%s failed: %+v", builtin, result)
						}
						list = result.Val
					}
					if list.Len() != count {
						b.Fatalf("list length = %d, want %d", list.Len(), count)
					}
				}
			})
		}
	}
}
