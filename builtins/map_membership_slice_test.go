package builtins

import (
	"fmt"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestMapMembershipAndSlice(t *testing.T) {
	session := NewSession(NewRegistry(), NoHost())
	ctx := newTestExecutionForSession(session)
	str, integer := types.NewStr, types.NewInt
	ordered := types.NewMap([][2]types.Value{
		{str("z"), str("repeat")}, {str("a"), str("other")}, {str("m"), str("repeat")},
	})
	numeric := types.NewMap([][2]types.Value{{str("a"), types.NewFloat(42)}})
	upperKey := types.NewMap([][2]types.Value{{str("KEY"), integer(1)}})
	missingKey := types.NewMap([][2]types.Value{{str("other"), integer(2)}})
	lowerKey := types.NewMap([][2]types.Value{{str("key"), integer(3)}})
	rows := types.NewList([]types.Value{upperKey, missingKey, lowerKey})
	for _, test := range []struct {
		name, builtin string
		args          []types.Value
		promote       bool
		want          types.Result
	}{
		{"first matching value in key order", "is_member", []types.Value{str("repeat"), ordered}, false, types.Ok(integer(2))},
		{"keys are not matches", "is_member", []types.Value{str("a"), ordered}, false, types.Ok(integer(0))},
		{"case sensitive default", "is_member", []types.Value{str("REPEAT"), ordered}, false, types.Ok(integer(0))},
		{"case insensitive flag", "is_member", []types.Value{str("REPEAT"), ordered, integer(0)}, false, types.Ok(integer(2))},
		{"empty map", "is_member", []types.Value{str("repeat"), types.NewMap(nil)}, false, types.Ok(integer(0))},
		{"mixed numeric types", "is_member", []types.Value{integer(42), numeric}, false, types.Ok(integer(0))},
		{"promoted numeric types", "is_member", []types.Value{integer(42), numeric}, true, types.Ok(integer(1))},
		{"slice skips misses", "slice", []types.Value{rows, str("KeY")}, false, types.Ok(types.NewList([]types.Value{integer(1), integer(3)}))},
		{"slice supplies the default", "slice", []types.Value{rows, str("KeY"), integer(9)}, false, types.Ok(types.NewList([]types.Value{integer(1), integer(9), integer(3)}))},
		{"slice rejects non-map rows", "slice", []types.Value{types.NewList([]types.Value{upperKey, integer(0)}), str("key")}, false, types.Err(types.E_INVARG)},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx.RuntimeOptions.PromoteNumbers = test.promote
			result, ok := session.CallByNameWithExecution(test.builtin, ctx, test.args)
			if !ok || result.Flow != test.want.Flow || result.Error != test.want.Error || !strictEqual(result.Val, test.want.Val) {
				t.Fatalf("%s returned %+v, want %+v", test.builtin, result, test.want)
			}
		})
	}
}

func BenchmarkMapMembershipAndSlice(b *testing.B) {
	session := NewSession(NewRegistry(), NoHost())
	ctx := newTestExecutionForSession(session)
	for _, size := range []int{200, 500} {
		pairs := make([][2]types.Value, size)
		rows := make([]types.Value, size)
		key := types.NewStr("row-key")
		for i := range pairs {
			value := types.NewInt(int64(i))
			pairs[i] = [2]types.Value{value, value}
			rows[i] = types.NewMap([][2]types.Value{{key, value}})
		}
		m := types.NewMap(pairs)
		for _, workload := range []struct {
			name, builtin string
			args          []types.Value
			want          int
		}{
			{"HitFirst", "is_member", []types.Value{types.NewInt(0), m}, 1},
			{"Miss", "is_member", []types.Value{types.NewInt(-1), m}, 0},
			{"Slice", "slice", []types.Value{types.NewList(rows), key}, size},
		} {
			b.Run(fmt.Sprintf("%s/%d", workload.name, size), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					result, ok := session.CallByNameWithExecution(workload.builtin, ctx, workload.args)
					if !ok || !result.IsNormal() {
						b.Fatalf("%s returned %+v", workload.builtin, result)
					}
					if workload.builtin == "slice" {
						if result.Val.Len() != workload.want {
							b.Fatalf("slice length = %d, want %d", result.Val.Len(), workload.want)
						}
					} else if result.Val.Int() != int64(workload.want) {
						b.Fatalf("is_member = %v, want %d", result.Val, workload.want)
					}
				}
			})
		}
	}
}
