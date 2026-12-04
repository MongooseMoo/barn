package store

import (
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func newPendingRootFixture(t testing.TB) *Store {
	t.Helper()
	s := NewStore()
	root := NewObjectBuilder(0)
	root.SetOwner(0)
	root.SetLocation(types.ObjNothing)
	if err := s.Add(root.Build()); err != nil {
		t.Fatal(err)
	}
	return s
}

func newPendingAnonymous(t testing.TB, s *Store, linked types.Value) types.Value {
	t.Helper()
	direct := s.DirectTxn()
	id, ec := direct.CreateObject(nil, 0, true)
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	if !linked.IsNone() {
		if ec := direct.DefineProperty(id, "next", NewProperty(linked, 0, PropRead, false, true)); ec != types.E_NONE {
			t.Fatal(ec)
		}
	}
	return types.NewAnon(id)
}

func TestAppendPendingFinalizationsPreservesMixedBatchOrder(t *testing.T) {
	s := newPendingRootFixture(t)
	leaf := newPendingAnonymous(t, s, types.None)
	oldLeaf := newPendingAnonymous(t, s, types.None)
	coveredByList := newPendingAnonymous(t, s, types.None)
	anonymousParent := newPendingAnonymous(t, s, oldLeaf)
	orphan := types.NewWaif(0, 0)
	shared := types.NewWaif(0, 0)
	otherWaif := types.NewWaif(0, 0).SetProperty("shared", shared)
	oldWaif := types.NewWaif(0, 0).SetProperty("child", orphan).SetProperty("leaf", leaf).SetProperty("shared", shared)
	alias := types.NewWaifWithIdentity(0, 0, oldWaif.WaifIdentity())
	replacement := types.NewWaif(0, 0).SetProperty("alias", alias)
	distinct := types.NewStr("distinct")
	composite := types.NewList([]types.Value{coveredByList})
	s.SetPendingFinalizations([]types.Value{oldWaif, oldLeaf, otherWaif, distinct})

	s.AppendPendingFinalizations([]types.Value{
		leaf, replacement, orphan, shared, leaf, composite, coveredByList, anonymousParent, distinct,
	})
	want := []types.Value{otherWaif, distinct, replacement, orphan, leaf, composite, anonymousParent}
	if got := s.TakePendingFinalizations(); !slices.EqualFunc(got, want, types.Value.Equal) {
		t.Fatalf("pending batch has %d values, want %d in the expected order", len(got), len(want))
	}
}

func BenchmarkAppendPendingFinalizationsMixedBatch(b *testing.B) {
	s := newPendingRootFixture(b)
	var queued, incoming []types.Value
	for branch := range 32 {
		anonymous := types.None
		waif := types.NewWaif(0, 0)
		for range 6 {
			anonymous = newPendingAnonymous(b, s, anonymous)
			waif = types.NewWaif(0, 0).SetProperty("child", waif)
		}
		queued = append(queued, waif, anonymous)
		if branch < 16 {
			if branch%4 == 0 {
				incoming = append(incoming, types.NewWaif(0, 0).SetProperty("child", waif),
					newPendingAnonymous(b, s, anonymous))
			} else {
				incoming = append(incoming, types.NewWaif(0, 0), newPendingAnonymous(b, s, types.None))
			}
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		s.SetPendingFinalizations(queued)
		b.StartTimer()
		s.AppendPendingFinalizations(incoming)
	}
	if got := len(s.TakePendingFinalizations()); got != 88 {
		b.Fatalf("pending values after append = %d, want 88", got)
	}
}
