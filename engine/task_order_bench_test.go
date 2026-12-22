package engine

import (
	"fmt"
	"sync"
	"testing"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
	"github.com/MongooseMoo/barn/vm"
)

// BenchmarkForksReadiedTogether times players who each fork 64 short tasks at
// once, on the server's dispatch path. ns/op is per wave of all the players.
func BenchmarkForksReadiedTogether(b *testing.B) {
	for _, players := range []int{1, 16} {
		for _, spin := range []int{0, 2000} {
			b.Run(fmt.Sprintf("players=%d/spin=%d", players, spin), func(b *testing.B) {
				store := dbstore.NewStore()
				for id := range players + 1 {
					object := dbstore.NewObjectBuilder(types.ObjID(id))
					object.SetOwner(types.ObjID(id))
					object.SetFlags(dbstore.FlagUser | dbstore.FlagWizard | dbstore.FlagProgrammer)
					if err := store.Add(object.Build()); err != nil {
						b.Fatal(err)
					}
				}
				var left sync.WaitGroup
				finished := builtins.BuiltinFunc(func(*builtins.Execution, []types.Value) types.Result {
					left.Done()
					return types.Ok(types.NewInt(0))
				})
				registry, err := builtins.NewRegistryFromDescriptors(config.Options{}.Capabilities(),
					append(vm.Descriptors(), testBuiltinSlot("finished", 0, 0, nil, &finished)))
				if err != nil {
					b.Fatal(err)
				}
				rt := newRuntimeWithRegistry(store, config.Options{}, 8, registry)
				defer rt.Stop()
				_, stop := driveReadyTasks(rt)
				defer stop()
				source := []string{fmt.Sprintf(`for i in [1..64] fork (0) for j in [1..%d] endfor finished(); endfork endfor`, spin)}
				for b.Loop() {
					left.Add(64 * players)
					for player := range players {
						go rt.StartEval(types.ObjID(player+1), source, func(EvalOutcome) {}, nil)
					}
					left.Wait()
				}
			})
		}
	}
}
