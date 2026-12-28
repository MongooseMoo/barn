package store

import (
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// A list of WAIFs that hold other WAIFs is measured against the size limit when
// it is built. Only growth past the limit or a changed reference matters.
func TestNestedWaifQuotaDependencies(t *testing.T) {
	const headroom = 300 // over three references: 100 bytes for each
	for _, tc := range []struct {
		name, target, field string
		value               func(other types.Value) types.Value
		stale               bool
	}{
		{"holder changes a number", "holder", "load", func(types.Value) types.Value { return types.NewFloat(2) }, false},
		{"held WAIF changes a number", "held", "load", func(types.Value) types.Value { return types.NewFloat(2) }, false},
		{"holder outgrows its share", "holder", "load", func(types.Value) types.Value { return types.NewStr(strings.Repeat("a", 400)) }, true},
		{"held WAIF outgrows its share", "held", "load", func(types.Value) types.Value { return types.NewStr(strings.Repeat("a", 400)) }, true},
		{"holder holds another WAIF", "holder", "child", func(o types.Value) types.Value { return o }, true},
		{"holder holds one more WAIF", "holder", "load", func(o types.Value) types.Value { return o }, true},
		{"held WAIF starts holding one", "held", "load", func(o types.Value) types.Value { return o }, true},
		{"holder lets its WAIF go", "holder", "child", func(types.Value) types.Value { return types.NewInt(0) }, true},
	} {
		for _, renew := range []bool{false, true} {
			name := tc.name
			if renew {
				name += " after renewal"
			}
			t.Run(name, func(t *testing.T) {
				s := atomicityFixture(t, 2)
				direct := s.DirectTxn()
				for _, slot := range []string{":load", ":child"} {
					mustDefine(t, direct, 0, slot, 0)
				}
				holder, held, other := types.NewWaif(0, 0), types.NewWaif(0, 0), types.NewWaif(0, 0)
				requireNone(t, "seed holder", direct.SetWaifProperty(holder, "load", types.NewFloat(1)))
				requireNone(t, "seed child", direct.SetWaifProperty(holder, "child", held))
				requireNone(t, "seed held", direct.SetWaifProperty(held, "load", types.NewFloat(1)))
				list := types.NewList2(holder, held)
				tx := s.BeginSnapshot(0)
				defer func() { tx.Release() }()
				if !tx.ValueBytesWithin(list, direct.ValueBytes(list)+headroom) {
					t.Fatal("the list did not fit")
				}
				if renew {
					next := tx.renewAtCurrentClock(nil)
					if next == nil {
						t.Fatal("could not renew an unchanged measurement")
					}
					tx = next
				}
				mustSet(t, tx, 1, "n", 1)
				target := holder
				if tc.target == "held" {
					target = held
				}
				requireNone(t, "concurrent write", s.DirectTxn().SetWaifProperty(target, tc.field, tc.value(other)))
				ec := tx.Commit()
				if tc.stale && (ec != types.E_INVARG || !tx.ValidationFailed()) {
					t.Fatalf("missed a change the measurement depends on: %v", ec)
				}
				if !tc.stale && ec != types.E_NONE {
					t.Fatalf("an unrelated change made the measurement stale: %v", ec)
				}
			})
		}
	}
}

// Every combination of growth that commits must leave the list within the limit.
func TestNestedWaifQuotaNeverAdmitsOversize(t *testing.T) {
	const headroom = 300
	for a := 0; a <= 400; a += 40 {
		for b := 0; b <= 400; b += 40 {
			s := atomicityFixture(t, 2)
			direct := s.DirectTxn()
			for _, slot := range []string{":load", ":child", ":again"} {
				mustDefine(t, direct, 0, slot, 0)
			}
			holder, held := types.NewWaif(0, 0), types.NewWaif(0, 0)
			for _, w := range []types.Value{holder, held} {
				requireNone(t, "seed", direct.SetWaifProperty(w, "load", types.NewStr("")))
			}
			requireNone(t, "child", direct.SetWaifProperty(holder, "child", types.NewList2(held, held)))
			requireNone(t, "again", direct.SetWaifProperty(holder, "again", held))
			list := types.NewList2(holder, holder)
			limit := direct.ValueBytes(list) + headroom
			tx := s.BeginSnapshot(0)
			if !tx.ValueBytesWithin(list, limit) {
				t.Fatal("the list did not fit")
			}
			mustSet(t, tx, 1, "n", 1)
			requireNone(t, "grow holder", s.DirectTxn().SetWaifProperty(holder, "load", types.NewStr(strings.Repeat("a", a))))
			requireNone(t, "grow held", s.DirectTxn().SetWaifProperty(held, "load", types.NewStr(strings.Repeat("b", b))))
			if ec, size := tx.Commit(), s.DirectTxn().ValueBytes(list); ec == types.E_NONE && size > limit {
				t.Errorf("growth of %d and %d committed at %d bytes, over the limit of %d", a, b, size, limit)
			}
			tx.Release()
		}
	}
}

// Building a list of WAIFs measures each new list once.
func BenchmarkWaifListQuota(b *testing.B) {
	for _, tc := range []struct {
		name   string
		waifs  int
		nested bool
	}{{"flat/4", 4, false}, {"flat/40", 40, false}, {"nested/40", 40, true}} {
		b.Run(tc.name, func(b *testing.B) {
			s := atomicityFixture(b, 2)
			direct := s.DirectTxn()
			for _, slot := range []string{":load", ":child"} {
				mustDefine(b, direct, 0, slot, 0)
			}
			waifs := make([]types.Value, tc.waifs)
			for i := range waifs {
				waifs[i] = types.NewWaif(0, 0)
				requireNone(b, "seed", direct.SetWaifProperty(waifs[i], "load", types.NewFloat(1)))
				if tc.nested {
					requireNone(b, "seed child", direct.SetWaifProperty(waifs[i], "child", types.NewWaif(0, 0)))
				}
			}
			tx := s.BeginSnapshot(0)
			defer tx.Release()
			b.ReportAllocs()
			for b.Loop() {
				if !tx.ValueBytesWithin(types.NewList(waifs), 1<<20) {
					b.Fatal("the list did not fit")
				}
				tx.invalidateWaifSizes()
			}
		})
	}
}
