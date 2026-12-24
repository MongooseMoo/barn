package vm

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestWaifQuotaMapReleaseOrder(t *testing.T) {
	machine := NewVM(nil, nil)
	m := types.NewEmptyMap()
	var want []types.Value
	for i := 40; i > 0; i-- {
		w := types.NewWaif(0, 0)
		want = append(want, w)
		m = m.MapSet(types.NewInt(int64(i)), w)
		machine.releaseLocal(m)
	}
	assertValuesEqual(t, "new references", machine.TakePendingWaifs(), want)
	machine.releaseLocal(m)
	assertValuesEqual(t, "retained queue", machine.PendingFinalizations, want)
	for i := range want {
		if machine.PendingWaifs[i] != want[len(want)-1-i] {
			t.Fatalf("refilled release queue out of order at %d", i)
		}
	}
}

// Exercise the append and index handlers, including the old local's release.
func BenchmarkWaifQuotaEdits(b *testing.B) {
	const n = 1000
	for _, op := range []string{"append", "replace", "map"} {
		b.Run(op, func(b *testing.B) {
			s := dbstore.NewStore()
			if err := s.Add(dbstore.NewObject(0, 0)); err != nil {
				b.Fatal(err)
			}
			session := newTestSession(BuildVMRegistry())
			initial := types.NewEmptyList()
			switch op {
			case "replace":
				initial = types.NewList(make([]types.Value, n))
			case "map":
				initial = types.NewEmptyMap()
			}
			for b.Loop() {
				machine := NewVM(s, session)
				ctx := task.NewContext()
				ctx.StoreTxn = s.BeginSnapshot(0)
				ctx.PendingEffects = []task.PendingEffect{{
					Kind:          task.PendingEffectServerOptions,
					ServerOptions: &task.PendingServerOptions{MaxListValueBytes: 1 << 24, MaxMapValueBytes: 1 << 24},
				}}
				machine.Context = ctx
				coll := initial
				for i := 1; i <= n; i++ {
					w := types.NewWaif(0, 0)
					var next types.Value
					if op == "append" {
						machine.Push(coll)
						machine.Push(w)
						if err := machine.executeListAppend(); err != nil {
							b.Fatal(err)
						}
						next = machine.Pop()
					} else {
						var ec types.ErrorCode
						next, ec = setAtIndex(session, ctx, coll, types.NewInt(int64(i)), w)
						if ec != types.E_NONE {
							b.Fatal(ec)
						}
					}
					machine.releaseLocal(coll)
					coll = next
				}
				ctx.StoreTxn.Release()
				if coll.Len() != n || len(machine.PendingWaifs) != n-1 {
					b.Fatal(coll.Len(), len(machine.PendingWaifs))
				}
			}
		})
	}
}
