package store

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func BenchmarkPropertyMutations(b *testing.B) {
	for _, mode := range []string{"clear-noop", "set-then-clear", "info-noop", "info-flip", "direct-clear-noop", "direct-info-noop"} {
		b.Run(mode, func(b *testing.B) {
			s, ids := immutFixture(b, 1)
			parent := ids[0]
			rw, r := PropRead|PropWrite, PropRead
			if ec := s.DirectTxn().DefineProperty(parent, "px", NewProperty(types.NewInt(1), parent, rw, false, true)); ec != types.E_NONE {
				b.Fatal(ec)
			}
			child, ec := s.DirectTxn().CreateObject([]types.ObjID{parent}, parent, false)
			if ec != types.E_NONE {
				b.Fatal(ec)
			}
			b.ReportAllocs()
			for b.Loop() {
				tx := s.DirectTxn()
				if mode != "direct-clear-noop" && mode != "direct-info-noop" {
					tx = s.BeginSnapshot(0)
				}
				for i := range 64 {
					switch mode {
					case "set-then-clear":
						if ec := tx.SetPropertyValue(child, "px", types.NewInt(int64(i))); ec != types.E_NONE {
							b.Fatal(ec)
						}
						fallthrough
					case "clear-noop", "direct-clear-noop":
						ec = tx.ClearLivePropertyOverride(child, "px", parent, nil)
					case "info-flip":
						if ec := tx.SetPropertyInfo(parent, "px", nil, &r); ec != types.E_NONE {
							b.Fatal(ec)
						}
						fallthrough
					case "info-noop", "direct-info-noop":
						ec = tx.SetPropertyInfo(parent, "px", nil, &rw)
					}
					if ec != types.E_NONE {
						b.Fatal(ec)
					}
				}
				if ec := tx.Commit(); ec != types.E_NONE {
					b.Fatal(ec)
				}
				tx.Release()
			}
		})
	}
}
