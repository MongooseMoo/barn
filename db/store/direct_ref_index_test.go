package store

import (
	"maps"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// fullScanAnonymousReachability is the walk persistentAnonymousReachability made
// before the direct-reference index: it seeds from every property value and the
// last_move of every live non-anonymous directory object (a checkpoint writes
// both). It is the oracle the index-seeded walk must equal.
func fullScanAnonymousReachability(s *Store, retained bool) map[types.ObjID]struct{} {
	s.mu.RLock()
	defer s.mu.RUnlock()
	reachable := make(map[types.ObjID]struct{})
	var queue []types.ObjID
	s.dir.forEach(func(_ types.ObjID, slot *objectSlot) bool {
		obj := slot.ptr.Load()
		if !validLiveObject(obj) || obj.anonymous {
			return true
		}
		lastMoveRefs := make(map[types.ObjID]struct{})
		types.CollectAnonymousRefs(obj.lastMove, lastMoveRefs, retained)
		for id := range lastMoveRefs {
			queue = append(queue, id)
		}
		for _, prop := range obj.properties.all() {
			refs := make(map[types.ObjID]struct{})
			types.CollectAnonymousRefs(prop.value, refs, retained)
			for id := range refs {
				queue = append(queue, id)
			}
		}
		return true
	})
	s.expandAnonymousReachabilityLocked(reachable, queue, retained)
	return reachable
}

// fullScanWaifTop is the top-level scan persistentWaifRootSet made before the
// index: every WAIF held directly by any live directory object's property values.
func fullScanWaifTop(s *Store) []types.Value {
	s.mu.RLock()
	defer s.mu.RUnlock()
	set := types.NewWaifSet(nil)
	s.dir.forEach(func(_ types.ObjID, slot *objectSlot) bool {
		obj := slot.ptr.Load()
		if !validLiveObject(obj) {
			return true
		}
		for _, prop := range obj.properties.all() {
			if prop.value.MayHoldFinalizable() {
				prop.value.VisitDirectFinalizationRefs(func(ref types.Value) { set.Add(ref) })
			}
		}
		return true
	})
	return set.Values
}

func sameWaif(a, b types.Value) bool { return a.WaifIdentity() == b.WaifIdentity() }

// indexCoverage records whether the drive ever gave the walks something to find,
// so a vacuous run cannot pass.
type indexCoverage struct{ anons, waifs, anonWaifs bool }

func (c *indexCoverage) require(t *testing.T, s *Store, step string) {
	t.Helper()
	for _, retained := range []bool{true, false} {
		got, want := s.persistentAnonymousReachability(retained), fullScanAnonymousReachability(s, retained)
		if !maps.Equal(got, want) {
			t.Fatalf("%s: anonymous reachability (retained=%v) = %v, full scan %v", step, retained, got, want)
		}
		c.anons = c.anons || len(want) > 0
	}
	top, wantTop := s.indexedWaifTop(), fullScanWaifTop(s)
	if !slices.EqualFunc(top, wantTop, sameWaif) {
		t.Fatalf("%s: indexed WAIF top = %v, full scan %v", step, top, wantTop)
	}
	c.waifs = c.waifs || len(wantTop) > 0
	for _, retained := range []bool{true, false} {
		// The root set also holds what every persistently reachable anonymous
		// object's values reach (issue #1918).
		want := types.NewWaifSet(nil)
		for _, waif := range wantTop {
			want.AddReachable(waif, retained)
		}
		before := want.Len()
		reachable := fullScanAnonymousReachability(s, retained)
		s.mu.RLock()
		for id := range reachable {
			if obj := s.lookupAnonymousLocked(id); obj != nil {
				want.AddReachable(obj.lastMove, retained)
				for _, prop := range obj.properties.all() {
					want.AddReachable(prop.value, retained)
				}
			}
		}
		s.mu.RUnlock()
		c.anonWaifs = c.anonWaifs || want.Len() > before
		got := s.persistentWaifRootSet(retained)
		same := got.Len() == want.Len()
		for _, waif := range want.Values {
			same = same && got.Has(waif)
		}
		if !same {
			t.Fatalf("%s: WAIF root set (retained=%v) = %v, full scan %v", step, retained, got.Values, want.Values)
		}
	}
}

func requireNoError(t *testing.T, step string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", step, err)
	}
}

func requireNone(t testing.TB, step string, ec types.ErrorCode) {
	t.Helper()
	if ec != types.E_NONE {
		t.Fatalf("%s: %v", step, ec)
	}
}

// The index-seeded walks equal the full scans after every kind of store write
// that calls noteWaifRootsChanged: commits (value set, override clear, define,
// definition delete, rename, recycle), direct recycle, recreate, chparent of
// numbered and anonymous objects, renumber, load (Add, AddAnonymous), anonymous
// creation, and in-place WAIF property changes.
func TestDirectRefIndexMatchesFullScan(t *testing.T) {
	s, ids := immutFixture(t, 2)
	a, b := ids[0], ids[1]
	d := s.DirectTxn()
	var cov indexCoverage
	step := func(name string) { t.Helper(); cov.require(t, s, name) }

	c, ec := d.CreateObject([]types.ObjID{a}, 0)
	requireNone(t, "create child", ec)
	slot := func(v types.Value) Property { return NewProperty(v, 0, PropRead|PropWrite, false, true) }
	requireNone(t, "define a.p", d.DefineProperty(a, "p", slot(types.NewInt(0))))
	requireNone(t, "define b.p", d.DefineProperty(b, "p", slot(types.NewInt(0))))
	step("define")

	anon := func() types.ObjID {
		t.Helper()
		id, ec := d.CreateObject([]types.ObjID{a}, 0, true)
		requireNone(t, "create anonymous", ec)
		return id
	}
	x1, x2, x3 := anon(), anon(), anon()
	step("create anonymous")

	commitWrite(t, s, func(tx *StoreTxn) types.ErrorCode { return tx.SetPropertyValue(a, "p", types.NewAnon(x1)) })
	step("numbered holds anonymous")
	commitWrite(t, s, func(tx *StoreTxn) types.ErrorCode { return tx.SetPropertyValue(x1, "p", types.NewAnon(x2)) })
	step("anonymous holds anonymous")
	commitWrite(t, s, func(tx *StoreTxn) types.ErrorCode { return tx.SetPropertyValue(x2, "p", types.NewWaif(a, 0)) })
	step("reachable anonymous holds a WAIF")

	w := types.NewWaif(a, 0)
	w.SetProperty("child", types.NewAnon(x3))
	commitWrite(t, s, func(tx *StoreTxn) types.ErrorCode {
		return tx.SetPropertyValue(b, "p", types.NewList([]types.Value{types.NewInt(1), w}))
	})
	step("waif in a list")
	w.SetProperty("child", types.NewAnon(x2))
	step("waif property in place")

	commitWrite(t, s, func(tx *StoreTxn) types.ErrorCode { return tx.SetPropertyValue(c, "p", types.NewAnon(x3)) })
	step("override on child")
	commitWrite(t, s, func(tx *StoreTxn) types.ErrorCode { return tx.ClearPropertyOverride(c, "p") })
	step("clear override")

	requireNone(t, "define with waif value", d.DefineProperty(a, "d", slot(types.NewWaif(a, 0))))
	step("direct define")
	commitWrite(t, s, func(tx *StoreTxn) types.ErrorCode { return tx.DeleteDefinedProperty(a, "d") })
	step("committed definition delete")
	commitWrite(t, s, func(tx *StoreTxn) types.ErrorCode { return tx.DefineProperty(a, "e", slot(types.NewAnon(x3))) })
	step("committed define")
	requireNone(t, "direct definition delete", d.DeleteDefinedProperty(a, "e"))
	step("direct definition delete")
	commitWrite(t, s, func(tx *StoreTxn) types.ErrorCode { return tx.RenameProperty(a, "p", "q") })
	step("rename")

	commitWrite(t, s, func(tx *StoreTxn) types.ErrorCode { return tx.SetPropertyValue(c, "q", types.NewAnon(x3)) })
	leaf, ec := d.CreateObject([]types.ObjID{c}, 0)
	requireNone(t, "create leaf", ec)
	commitWrite(t, s, func(tx *StoreTxn) types.ErrorCode { return tx.SetPropertyValue(leaf, "q", types.NewAnon(x3)) })
	step("override inherited slot on leaf")
	requireNone(t, "chparent numbered", s.ChangeParents(c, []types.ObjID{b}))
	step("chparent drops overrides on the moved object and its leaf")
	requireNone(t, "define c.q", d.DefineProperty(c, "q", slot(types.NewInt(0))))
	commitWrite(t, s, func(tx *StoreTxn) types.ErrorCode { return tx.SetPropertyValue(leaf, "q", w) })
	step("leaf holds inherited WAIF before recycle")
	requireNoError(t, "recycle ancestor", s.Recycle(c))
	step("recycle removes descendant WAIF override")
	requireNone(t, "chparent anonymous", s.ChangeParents(x1, []types.ObjID{b}))
	step("chparent anonymous")

	spare, ec := d.CreateObject(nil, 0)
	requireNone(t, "create spare", ec)
	requireNoError(t, "direct recycle", s.Recycle(spare))
	step("direct recycle")
	requireNoError(t, "renumber", s.Renumber(a, spare))
	step("renumber")
	requireNoError(t, "recreate", s.Recreate(a, types.ObjNothing, 0))
	step("recreate")
	requireNoError(t, "direct recycle of a holder", s.Recycle(spare))
	step("direct recycle of a holder")
	requireNoError(t, "recycle anonymous", s.Recycle(x2))
	step("recycle anonymous")
	commitWrite(t, s, func(tx *StoreTxn) types.ErrorCode { ec := tx.RecycleObject(b, nil); return ec })
	step("committed recycle")

	x4 := anon()
	loaded := func(id types.ObjID, anonymous bool, v types.Value) *Object {
		builder := NewObjectBuilder(id)
		builder.SetAnonymous(anonymous)
		builder.SetProperty("held", slot(v))
		return builder.Build()
	}
	requireNoError(t, "load numbered", s.Add(loaded(s.NextID(), false, types.NewList([]types.Value{types.NewAnon(x4), types.NewWaif(spare, 0)}))))
	step("load numbered")
	requireNoError(t, "load anonymous in directory", s.Add(loaded(s.NextID(), true, types.NewWaif(spare, 0))))
	step("load anonymous in directory")
	s.AddAnonymous(loaded(s.NextAnonymousID(), true, types.NewWaif(spare, 0)))
	step("load anonymous")

	if !cov.anons || !cov.waifs || !cov.anonWaifs {
		t.Fatalf("vacuous drive: anonymous refs seen %v, WAIF refs seen %v, anonymous-held WAIFs seen %v", cov.anons, cov.waifs, cov.anonWaifs)
	}
}

func lastMoveFrom(source types.Value) types.Value {
	return types.NewMap([][2]types.Value{
		{types.NewStr("source"), source},
		{types.NewStr("time"), types.NewInt(0)},
	})
}

func requireAnonymousReachable(t *testing.T, s *Store, step string, id types.ObjID, want bool) {
	t.Helper()
	reachable := s.PersistentAnonymousReachability()
	if _, got := reachable[id]; got != want {
		t.Fatalf("%s: anonymous #%d persistently reachable = %v, want %v", step, id, got, want)
	}
	collectible := slices.Contains(s.AnonymousRecycleCandidates(reachable, 0), id)
	if collectible == want {
		t.Fatalf("%s: anonymous #%d recycle candidate = %v, want %v", step, id, collectible, !want)
	}
}

// A database can load an anonymous reference in a numbered object's last_move,
// and a checkpoint writes last_move like a property value, so the anonymous
// object it names (and what that object's own last_move names) is persistently
// reachable. A later move replaces last_move with a numbered source, and the
// anonymous object becomes collectible.
func TestLastMoveAnonymousRefsArePersistentRoots(t *testing.T) {
	s, ids := immutFixture(t, 1)
	room := ids[0]
	var cov indexCoverage

	loadAnonymous := func(lastMove types.Value) types.ObjID {
		t.Helper()
		builder := NewObjectBuilder(s.NextAnonymousID())
		builder.SetAnonymous(true)
		builder.SetLastMove(lastMove)
		s.AddAnonymous(builder.Build())
		return builder.ID()
	}
	inner := loadAnonymous(types.NewEmptyMap())
	outer := loadAnonymous(lastMoveFrom(types.NewAnon(inner)))

	holder := NewObjectBuilder(s.NextID())
	holder.SetLocation(types.ObjNothing)
	holder.SetLastMove(lastMoveFrom(types.NewAnon(outer)))
	requireNoError(t, "load holder", s.Add(holder.Build()))
	cov.require(t, s, "load")
	requireAnonymousReachable(t, s, "load", outer, true)
	requireAnonymousReachable(t, s, "load", inner, true)

	requireNone(t, "move holder", commitMove(t, s, holder.ID(), room, 0))
	cov.require(t, s, "move replaces last_move")
	requireAnonymousReachable(t, s, "move", outer, false)
	requireAnonymousReachable(t, s, "move", inner, false)

	if !cov.anons {
		t.Fatalf("vacuous drive: no anonymous reference was ever reachable")
	}
}

// Preparing a holder beside its previous entry gives the references, and the
// gains and losses, that rebuilding both gives.
func TestDiffedDirectRefsMatchRebuild(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	pool := make([]types.Value, 60)
	for i := range pool {
		if i%7 == 0 {
			pool[i] = types.NewAnon(types.ObjID(1000 + i))
		} else {
			pool[i] = types.NewWaif(1, 2)
		}
	}
	image := func(lists [][]types.Value) *Object {
		obj := NewObject(5, 2)
		for i, list := range lists {
			obj.properties.put(string(rune('a'+i)), Property{value: types.NewList(list)})
		}
		return obj
	}
	diffed, moved, repeated := 0, 0, 0
	for range 4000 {
		lists := make([][]types.Value, 3)
		for i := range lists {
			for range 4 + rng.IntN(12) {
				lists[i] = append(lists[i], pool[rng.IntN(len(pool))])
			}
		}
		prev := newDirectRefHolder(5, image(lists))
		for range 1 + rng.IntN(3) {
			list := &lists[rng.IntN(len(lists))]
			at := rng.IntN(len(*list) + 1)
			switch ref := pool[rng.IntN(len(pool))]; {
			case at < len(*list) && rng.IntN(2) == 0:
				*list = slices.Delete(slices.Clone(*list), at, at+1+rng.IntN(len(*list)-at))
			default:
				*list = slices.Insert(slices.Clone(*list), at, ref)
			}
		}
		next := image(lists)
		want := newDirectRefHolder(5, next)
		got, ok := diffDirectRefs(prev, 5, next)
		if !ok {
			continue
		}
		diffed++
		if !slices.EqualFunc(got.refs, want.refs, sameRef) {
			t.Fatalf("references = %v, want %v", got.refs, want.refs)
		}
		net := func(from, without []types.Value) map[finalizerKey]bool {
			keys := map[finalizerKey]bool{}
			for _, ref := range from {
				if !containsRef(without, ref) {
					keys[finalizerKeyOf(ref)] = true
				}
			}
			return keys
		}
		c := got.change
		if g, w := net(c.gained, c.lost), net(want.refs, prev.refs); !maps.Equal(g, w) {
			t.Fatalf("gained %v, want %v", g, w)
		}
		if l, w := net(c.lost, c.gained), net(prev.refs, want.refs); !maps.Equal(l, w) {
			t.Fatalf("lost %v, want %v", l, w)
		}
		if len(net(c.gained, nil)) != len(net(c.gained, c.lost)) {
			moved++
		}
		if len(got.refs) == len(prev.refs) {
			repeated++
		}
	}
	if diffed < 1000 || moved == 0 || repeated == 0 {
		t.Fatalf("diffed %d, moved %d, same length %d: the walk was not exercised", diffed, moved, repeated)
	}
}

// Dropping any number of references in a row needs no rebuild; adding many does.
func TestDiffedDirectRefsFollowLargeDrops(t *testing.T) {
	refs := make([]types.Value, 500)
	for i := range refs {
		refs[i] = types.NewWaif(1, 2)
	}
	image := func(list []types.Value) *Object {
		obj := NewObject(5, 2)
		obj.properties.put("records", Property{value: types.NewList(list)})
		return obj
	}
	got, ok := diffDirectRefs(newDirectRefHolder(5, image(refs[:499])), 5, image(refs[300:]))
	if !ok || !slices.EqualFunc(got.refs, refs[300:], sameRef) || len(got.change.lost) != 300 || len(got.change.gained) != 1 {
		t.Fatalf("a drop of 300 with one addition: ok=%v, %d references", ok, len(got.refs))
	}
	if _, ok := diffDirectRefs(newDirectRefHolder(5, image(refs[:300])), 5, image(refs)); ok {
		t.Fatal("200 additions were looked up one by one")
	}
}

// BenchmarkRefreshLargeHolder is one commit's index work for an object that
// holds 5,000 WAIFs and gains one.
func BenchmarkRefreshLargeHolder(b *testing.B) {
	refs := make([]types.Value, 5000)
	for i := range refs {
		refs[i] = types.NewWaif(1, 2)
		refs[i].WaifFinalizerTag().Stamp(1)
	}
	s := NewStore()
	images := [2]*Object{}
	for i := range images {
		images[i] = NewObject(5, 2)
		images[i].properties.put("records", Property{value: types.NewList(refs[:len(refs)-1+i])})
	}
	if err := s.Add(images[0]); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		s.dir.slot(5).ptr.Store(images[i%2])
		s.refreshDirectRefs(5)
	}
}
