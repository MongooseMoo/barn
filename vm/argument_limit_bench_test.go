package vm

import (
	"testing"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// Every builtin and verb call with two or more arguments makes this check.
func BenchmarkArgumentLimit(b *testing.B) {
	machine := NewVM(nil, builtins.NewSession(builtins.NewRegistry(), builtins.NoHost()))
	machine.Context = task.NewContext()
	object, name := types.NewObj(5), types.NewStr("description")
	small := types.NewMap([][2]types.Value{{types.NewStr("a"), types.NewInt(1)}, {types.NewStr("b"), types.NewInt(2)}})
	big := make([]types.Value, 100)
	for i := range big {
		big[i] = types.NewInt(int64(i))
	}
	for _, tc := range []struct {
		name string
		args []types.Value
	}{
		{"object_name", []types.Value{object, name}},
		{"map_key", []types.Value{small, name}},
		{"long_list", []types.Value{types.NewList(big), object}},
		{"four", []types.Value{object, name, types.NewInt(1), small}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			for b.Loop() {
				if err := machine.checkArgList(tc.args); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
