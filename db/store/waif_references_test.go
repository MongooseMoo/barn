package store

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// The containment check of a WAIF property write walks every WAIF the new
// value reaches. It needs only what those WAIFs refer to.
func TestWaifReferenceVisitDependsOnReferencesOnly(t *testing.T) {
	first, second := types.NewWaif(0, 0), types.NewWaif(0, 0)
	list := func(v types.Value) types.Value { return types.NewList([]types.Value{v}) }
	for _, tc := range []struct {
		name, field string
		value       types.Value
		stale       bool
	}{
		{"unrelated value", "load", types.NewFloat(2), false},
		{"new unrelated field", "extra", types.NewInt(1), false},
		{"replaced reference", "held", list(second), true},
		{"removed reference", "held", types.NewInt(0), true},
		{"reference in another field", "load", list(second), true},
		{"reference in a new field", "extra", second, true},
	} {
		for _, renew := range []bool{false, true} {
			name := tc.name
			if renew {
				name += " after renewal"
			}
			t.Run(name, func(t *testing.T) {
				s := atomicityFixture(t, 2)
				for _, slot := range []string{":load", ":held", ":extra"} {
					mustDefine(t, s.DirectTxn(), 0, slot, 0)
				}
				w := types.NewWaif(0, 0)
				requireNone(t, "seed load", s.DirectTxn().SetWaifProperty(w, "load", types.NewFloat(1)))
				requireNone(t, "seed held", s.DirectTxn().SetWaifProperty(w, "held", list(first)))
				tx := s.BeginSnapshot(0)
				defer func() { tx.Release() }()
				var seen []types.Value
				requireNone(t, "visit", tx.VisitWaifReferences(w, func(v types.Value) bool {
					seen = append(seen, v)
					return true
				}))
				if len(seen) != 1 || !seen[0].Equal(list(first)) {
					t.Fatalf("visited %v, want only the list holding a WAIF", seen)
				}
				if renew {
					next := tx.renewAtCurrentClock(nil)
					if next == nil {
						t.Fatal("could not renew unchanged references")
					}
					tx = next
				}
				mustSet(t, tx, 1, "n", 1)
				requireNone(t, "concurrent write", s.DirectTxn().SetWaifProperty(w, tc.field, tc.value))
				ec := tx.Commit()
				if tc.stale && (ec != types.E_INVARG || !tx.ValidationFailed()) {
					t.Fatalf("missed a changed reference: %v", ec)
				}
				if !tc.stale && ec != types.E_NONE {
					t.Fatalf("an unrelated field made the visit stale: %v", ec)
				}
			})
		}
	}
}

func TestWaifReferenceVisitorPublishesOnlyWrittenFields(t *testing.T) {
	s := atomicityFixture(t, 2)
	w := types.NewWaif(0, 0).SetProperty("load", types.NewInt(1)).SetProperty("n", types.NewInt(5))
	reader, writer := s.BeginSnapshot(0), s.BeginSnapshot(0)
	defer reader.Release()
	defer writer.Release()
	waifNumber(t, reader, w, 5)
	mustSet(t, reader, 1, "n", 1)
	requireNone(t, "visit", writer.VisitWaifReferences(w, func(types.Value) bool { return true }))
	requireNone(t, "write", writer.SetWaifProperty(w, "load", types.NewInt(2)))
	mustCommit(t, writer)
	requireNone(t, "reader of another field", reader.Commit())
}

func TestWaifReferenceVisitUsesStagedValuesAndStops(t *testing.T) {
	s := atomicityFixture(t, 1)
	child := types.NewWaif(0, 0)
	w := types.NewWaif(0, 0).SetProperty("a", child).SetProperty("b", child).SetProperty("n", types.NewInt(1))
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	count := func(more bool) (n int) {
		requireNone(t, "visit", tx.VisitWaifReferences(w, func(types.Value) bool { n++; return more }))
		return n
	}
	if all, one := count(true), count(false); all != 2 || one != 1 {
		t.Fatalf("published image: visited %d and %d, want 2 and 1", all, one)
	}
	requireNone(t, "stage", tx.SetWaifProperty(w, "a", types.NewInt(0)))
	if all := count(true); all != 1 {
		t.Fatalf("staged image: visited %d, want 1", all)
	}
	requireNone(t, "stage", tx.SetWaifProperty(w, "c", child))
	if all, one := count(true), count(false); all != 2 || one != 1 {
		t.Fatalf("staged image: visited %d and %d, want 2 and 1", all, one)
	}
}
