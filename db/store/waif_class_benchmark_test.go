package store

import (
	"fmt"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func BenchmarkSyncWaifClassDefinitions(b *testing.B) {
	for _, mode := range []string{"shared-class", "own-value-write", "direct"} {
		b.Run(mode, func(b *testing.B) {
			s := NewStore()
			const class types.ObjID = 5
			for id := types.ObjID(0); id <= class; id++ {
				obj := NewObjectBuilder(id)
				if id > 0 {
					obj.SetParents([]types.ObjID{id - 1})
				}
				if err := s.Add(obj.Build()); err != nil {
					b.Fatal(err)
				}
				for i := range 16 {
					name := fmt.Sprintf(":%d_%d", id, i)
					if ec := s.DirectTxn().DefineProperty(id, name, NewProperty(types.NewInt(0), id, PropRead, false, true)); ec != types.E_NONE {
						b.Fatal(ec)
					}
				}
			}
			if ec := s.DirectTxn().DefineProperty(class, "counter", NewProperty(types.NewInt(0), class, PropRead, false, true)); ec != types.E_NONE {
				b.Fatal(ec)
			}
			waifs := make([]types.Value, 64)
			for i := range waifs {
				waifs[i] = types.NewWaif(class, 0)
				if ec := s.DirectTxn().SetWaifProperty(waifs[i], "5_0", types.NewInt(1)); ec != types.E_NONE {
					b.Fatal(ec)
				}
			}
			b.ReportAllocs()
			for b.Loop() {
				tx := s.DirectTxn()
				if mode != "direct" {
					tx = s.BeginSnapshot(0)
				}
				if mode == "own-value-write" {
					if ec := tx.SetPropertyValue(class, "counter", types.NewInt(1)); ec != types.E_NONE {
						b.Fatal(ec)
					}
				}
				for _, w := range waifs {
					if got, ec := tx.SyncWaifProperties(w); ec != types.E_NONE || got != class {
						b.Fatalf("class synchronization = %v, %v", got, ec)
					}
				}
				tx.Release()
			}
		})
	}
}

func BenchmarkRenameWideWaifClass(b *testing.B) {
	s := NewStore()
	if err := s.Add(NewObject(0, 0)); err != nil {
		b.Fatal(err)
	}
	for range 2048 {
		if _, ec := s.DirectTxn().CreateObject([]types.ObjID{0}, 0); ec != types.E_NONE {
			b.Fatal(ec)
		}
	}
	from, to := ":old", ":new"
	if ec := s.DirectTxn().DefineProperty(0, from, NewProperty(types.NewInt(0), 0, PropRead, false, true)); ec != types.E_NONE {
		b.Fatal(ec)
	}
	b.ReportAllocs()
	for b.Loop() {
		if ec := s.DirectTxn().RenameProperty(0, from, to); ec != types.E_NONE {
			b.Fatal(ec)
		}
		from, to = to, from
	}
}
