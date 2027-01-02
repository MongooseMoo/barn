package types

import (
	"fmt"
	"slices"
	"testing"
)

func TestMapWaifSizeUsesStoredEntries(t *testing.T) {
	w := NewWaif(1, 1)
	m := NewEmptyMap()
	want := ListVarOverhead
	for i := range 40 {
		key := NewInt(int64(i))
		m = m.MapSet(key, w)
		want += MapEntryOverhead + ValueBytes(key) + ValueBytes(w)
		if got := ValueBytes(m); got != want || m.mapHasToastRoot() {
			t.Fatalf("size %d, want %d, tree built %v", got, want, m.mapHasToastRoot())
		}
	}
	// The tree keeps one of two list keys. Only the visible pair counts.
	key := NewSingletonList(NewInt(1))
	m = NewMap([][2]Value{{key, w}, {NewSingletonList(NewInt(2)), NewStr("hidden")}})
	if got, want := ValueBytes(m), ListVarOverhead+MapEntryOverhead+ValueBytes(key)+ValueBytes(w); got != want {
		t.Fatalf("exceptional map size %d, want %d", got, want)
	}
}

func TestMapFinalizationMaintainsOrderAndMultiplicity(t *testing.T) {
	first, second := NewWaif(1, 1), NewWaif(1, 1)
	anon := NewAnon(7)
	pairs := [][2]Value{
		{NewInt(9), second}, {NewInt(2), first}, {NewInt(10), first},
		{first, NewSingletonList(anon)}, {NewStr("B"), NewAnon(10)},
	}
	// Numbered keys precede strings, which precede WAIF keys.
	want := []Value{first, second, first, NewAnon(10), first, anon}
	inline := NewMap(pairs)
	for i := range 40 {
		pairs = append(pairs, [2]Value{NewInt(int64(i + 100)), NewInt(0)})
	}
	bulk := NewMap(pairs)
	for _, m := range []Value{inline, bulk, bulk.MapSet(NewStr("extra"), NewInt(1))} {
		var got []Value
		m.VisitDirectFinalizationRefs(func(v Value) { got = append(got, v) })
		if !slices.Equal(got, want) {
			t.Fatalf("direct references = %v, want %v", got, want)
		}
		waifs := NewWaifSet(nil)
		waifs.AddReachable(m, true)
		if !slices.Equal(waifs.Values, []Value{first, second}) {
			t.Fatalf("WAIF order = %v, want %v", waifs.Values, []Value{first, second})
		}
		if m.mapHasToastRoot() {
			t.Error("mixed references built an ordered lookup tree")
		}
		anons := make(map[ObjID]struct{})
		CollectAnonymousRefs(m, anons, true)
		_, firstFound := anons[7]
		_, secondFound := anons[10]
		if len(anons) != 2 || !firstFound || !secondFound {
			t.Fatalf("anonymous refs %v, cached tree %v", anons, m.mapHasToastRoot())
		}
	}
}

func TestMapFinalizationOrdersDenseReferences(t *testing.T) {
	m := NewEmptyMap()
	for i := 2 * mapFlatLimit; i > 0; i-- {
		m = m.MapSet(NewInt(int64(i)), NewAnon(ObjID(i)))
	}
	var n int
	m.VisitDirectFinalizationRefs(func(ref Value) {
		n++
		if ref != NewAnon(ObjID(n)) {
			t.Fatalf("reference %d = %v", n, ref)
		}
	})
	if n != m.Len() || m.mapHasToastRoot() {
		t.Fatalf("visited %d of %d references, tree cached %v", n, m.Len(), m.mapHasToastRoot())
	}
}

func TestMapFinalizationAvoidsTreeForRepeatedReferences(t *testing.T) {
	waif := NewWaif(1, 1)
	shared := NewList([]Value{waif, NewAnon(7)})
	m := NewEmptyMap()
	for i := range 40 {
		m = m.MapSet(NewInt(int64(i)), shared)
	}
	visits := 0
	m.VisitDirectFinalizationRefs(func(Value) { visits++ })
	waifs := NewWaifSet(nil)
	waifs.AddReachable(m, true)
	anons := make(map[ObjID]struct{})
	CollectAnonymousRefs(m, anons, true)
	if _, ok := anons[7]; visits != 80 || !waifs.Has(waif) || waifs.Len() != 1 || !ok || len(anons) != 1 || m.mapHasToastRoot() {
		t.Fatalf("visits %d, WAIFs %v, anonymous refs %v, cached tree %v", visits, waifs.Values, anons, m.mapHasToastRoot())
	}
}

func TestMapFinalizationSkipsPairsOmittedByTheTree(t *testing.T) {
	kept, dropped := NewWaif(1, 1), NewWaif(1, 1)
	kept.SetProperty("anon", NewAnon(7))
	dropped.SetProperty("anon", NewAnon(8))
	pairs := [][2]Value{{NewSingletonList(NewInt(1)), kept}, {NewSingletonList(NewInt(2)), dropped}}
	inline := NewMap(pairs)
	for i := range 40 {
		pairs = append(pairs, [2]Value{NewInt(int64(i + 100)), NewInt(0)})
	}
	bulk := NewMap(pairs)
	for _, m := range []Value{inline, bulk, bulk.MapSet(NewStr("extra"), NewInt(1))} {
		anons := make(map[ObjID]struct{})
		CollectAnonymousRefs(m, anons, false)
		if _, ok := anons[7]; !ok || len(anons) != 1 || m.mapHasToastRoot() {
			t.Fatalf("anonymous refs %v, cached tree %v", anons, m.mapHasToastRoot())
		}
		var got []Value
		m.VisitDirectFinalizationRefs(func(v Value) { got = append(got, v) })
		waifs := NewWaifSet(nil)
		waifs.AddReachable(m, false)
		if !slices.Equal(got, []Value{kept}) || !slices.Equal(waifs.Values, []Value{kept}) {
			t.Fatalf("direct roots %v and WAIF set %v, want only %v", got, waifs.Values, kept)
		}
	}
}

func TestMapFinalizationPreservesWAIFIdentityExpansion(t *testing.T) {
	first := NewWaif(1, 1)
	alias := NewWaifWithIdentity(1, 1, first.WaifIdentity())
	first.SetProperty("child", NewAnon(7))
	alias.SetProperty("child", NewAnon(8))
	m := NewMap([][2]Value{{NewInt(2), alias}, {NewInt(1), first}})
	refs := make(map[ObjID]struct{})
	CollectAnonymousRefs(m, refs, false)
	if len(refs) != 2 {
		t.Fatalf("independent WAIF roots: got %v, want IDs 7 and 8", refs)
	}
	wrapper := NewWaif(1, 1).SetProperty("map", m)
	clear(refs)
	CollectAnonymousRefs(wrapper, refs, false)
	if _, ok := refs[7]; !ok || len(refs) != 1 {
		t.Fatalf("shared WAIF traversal: got %v, want only ID 7", refs)
	}
}

func TestReachableWaifValuesSelectCurrentOrRetained(t *testing.T) {
	owner, old, current := NewWaif(1, 1), NewWaif(1, 1), NewWaif(1, 1)
	old.SetProperty("id", NewAnon(7))
	current.SetProperty("id", NewAnon(8))
	current.SetProperty("cycle", owner)
	owner.SetProperty("child", old)
	clock := new(WaifDomain)
	if _, ok := owner.WaifImageAt(clock, 0); !ok {
		t.Fatal("attaching WAIF failed")
	}
	owner.PublishWaifImage(clock, 1, map[string]Value{"child": current}, nil, false)
	for _, retained := range []bool{false, true} {
		roots := NewWaifSet(nil)
		roots.AddReachable(owner, retained)
		refs := make(map[ObjID]struct{})
		CollectAnonymousRefs(owner, refs, retained)
		_, hasOld := refs[7]
		_, hasCurrent := refs[8]
		if !roots.Has(owner) || !roots.Has(current) || roots.Has(old) != retained || hasOld != retained || !hasCurrent {
			t.Fatalf("retained %v: WAIFs %v, anonymous IDs %v", retained, roots.Values, refs)
		}
	}
}

func BenchmarkCurrentWaifReferences(b *testing.B) {
	w := NewWaif(1, 1)
	for i := range 256 {
		w.SetProperty(fmt.Sprint(i), NewInt(int64(i)))
	}
	w.SetProperty("ref", NewAnon(7))
	w.WaifImageAt(new(WaifDomain), 0)
	refs := make(map[ObjID]struct{})
	b.ReportAllocs()
	for b.Loop() {
		clear(refs)
		CollectAnonymousRefs(w, refs, false)
	}
}

func BenchmarkMapFinalization(b *testing.B) {
	waif := NewWaif(1, 1)
	anon := NewAnon(7)
	for _, size := range []int{100, 1000} {
		b.Run(fmt.Sprintf("release/%d", size), func(b *testing.B) {
			b.ReportAllocs()
			var count int
			for b.Loop() {
				m := NewEmptyMap()
				for i := range size {
					m.VisitDirectFinalizationRefs(func(Value) { count++ })
					m = m.MapSet(NewInt(int64(i)), waif)
				}
			}
			if count != b.N*size*(size-1)/2 {
				b.Fatalf("visited %d references", count)
			}
		})
		for _, operation := range []string{"waif-reachability", "anonymous-reachability"} {
			b.Run(fmt.Sprintf("%s/%d", operation, size), func(b *testing.B) {
				m := NewEmptyMap()
				for i := range size {
					m = m.MapSet(NewInt(int64(i)), NewList([]Value{waif, anon}))
				}
				refs := make(map[ObjID]struct{})
				b.ReportAllocs()
				for b.Loop() {
					if operation == "waif-reachability" {
						roots := NewWaifSet(nil)
						roots.AddReachable(m, true)
						if roots.Len() != 1 || !roots.Has(waif) {
							b.Fatal("missing WAIF")
						}
					} else {
						clear(refs)
						CollectAnonymousRefs(m, refs, true)
						if _, ok := refs[anon.ID()]; !ok || len(refs) != 1 {
							b.Fatalf("wrong anonymous IDs: %v", refs)
						}
					}
				}
			})
		}
	}
}
