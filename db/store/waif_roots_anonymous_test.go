package store

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// requireRootSetHas checks both the semantic and the committed root sets.
func requireRootSetHas(t *testing.T, s *Store, step string, want ...types.Value) {
	t.Helper()
	for _, retained := range []bool{true, false} {
		set := s.persistentWaifRootSet(retained)
		for _, waif := range want {
			if !set.Has(waif) {
				t.Fatalf("%s: WAIF root set (retained=%v) is missing %v", step, retained, waif)
			}
		}
	}
}

// A WAIF held only by a persistently reachable anonymous object is live, as a
// Toast WAIF referenced from a live anonymous object's property keeps a
// nonzero refcount (issue #1918). Covers obj -> anon -> waif,
// obj -> waif -> anon -> waif, and a write to the anonymous object after the
// root set was memoized.
func TestPersistentWaifRootSetFollowsAnonymousObjects(t *testing.T) {
	s, ids := immutFixture(t, 2)
	a, b := ids[0], ids[1]
	d := s.DirectTxn()
	slot := func(v types.Value) Property { return NewProperty(v, 0, PropRead|PropWrite, false, true) }
	requireNone(t, "define a.p", d.DefineProperty(a, "p", slot(types.NewInt(0))))
	requireNone(t, "define b.p", d.DefineProperty(b, "p", slot(types.NewInt(0))))
	anon := func() types.ObjID {
		t.Helper()
		id, ec := d.CreateObject([]types.ObjID{a}, 0, true)
		requireNone(t, "create anonymous", ec)
		return id
	}

	// #a.p = anon x; x.p = w1.
	x := anon()
	w1 := types.NewWaif(a, 0)
	commitWrite(t, s, func(tx *StoreTxn) types.ErrorCode { return tx.SetPropertyValue(x, "p", w1) })
	commitWrite(t, s, func(tx *StoreTxn) types.ErrorCode { return tx.SetPropertyValue(a, "p", types.NewAnon(x)) })
	requireRootSetHas(t, s, "obj -> anon -> waif", w1)

	// #b.p = {outer}; outer.child = anon y; y.p = w2.
	y := anon()
	w2 := types.NewWaif(a, 0)
	commitWrite(t, s, func(tx *StoreTxn) types.ErrorCode { return tx.SetPropertyValue(y, "p", w2) })
	outer := types.NewWaif(a, 0)
	outer.SetProperty("child", types.NewAnon(y))
	commitWrite(t, s, func(tx *StoreTxn) types.ErrorCode {
		return tx.SetPropertyValue(b, "p", types.NewList([]types.Value{outer}))
	})
	requireRootSetHas(t, s, "obj -> waif -> anon -> waif", outer, w1, w2)

	// Memoized, then the anonymous object takes a new WAIF.
	_ = s.PersistentWaifRootSet()
	w3 := types.NewWaif(a, 0)
	commitWrite(t, s, func(tx *StoreTxn) types.ErrorCode { return tx.SetPropertyValue(x, "p", w3) })
	requireRootSetHas(t, s, "anonymous write after memo", w3, w2)
	if s.PersistentWaifRootSet().Has(w1) {
		t.Fatalf("w1 left x.p but is still in the root set")
	}

	// An anonymous object nothing persistent holds keeps its WAIF out.
	z := anon()
	w4 := types.NewWaif(a, 0)
	commitWrite(t, s, func(tx *StoreTxn) types.ErrorCode { return tx.SetPropertyValue(z, "p", w4) })
	if s.PersistentWaifRootSet().Has(w4) || s.CommittedWaifRootSet().Has(w4) {
		t.Fatalf("w4 is held only by an unreachable anonymous object but is in the root set")
	}
}
