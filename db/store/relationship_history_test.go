package store

import (
	"maps"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestAncestorsListReuse(t *testing.T) {
	s, ids := immutFixture(t, 4)
	child, parent, first, second := ids[0], ids[1], ids[2], ids[3]
	mustOK(t, s.ChangeParents(child, []types.ObjID{parent}))
	mustOK(t, s.ChangeParents(parent, []types.ObjID{first}))
	snapshot := s.BeginSnapshot(0)
	defer snapshot.Release()
	direct := s.DirectTxn()
	check := func(tx *StoreTxn, self bool, want ...types.ObjID) {
		t.Helper()
		a, ec := tx.AncestorsList(child, self, types.NewObj(child))
		mustOK(t, ec)
		b, ec := tx.AncestorsList(child, self, types.NewObj(child))
		mustOK(t, ec)
		if !a.Identical(types.NewObjectList(want)) || !a.SharesStorage(b) {
			t.Fatalf("ancestors %v, want shared %v", a, want)
		}
	}
	for _, tx := range []*StoreTxn{direct, snapshot} {
		check(tx, true, child, parent, first)
		check(tx, false, parent, first)
	}
	mustOK(t, s.ChangeParents(parent, []types.ObjID{second}))
	check(direct, false, parent, second)
	check(snapshot, false, parent, first)
	if _, ok := snapshot.parentsReads.get(parent); !ok {
		t.Fatal("lost parent dependency on cache hit")
	}
	mustOK(t, snapshot.AdoptLiveRelationships(parent))
	check(snapshot, false, parent, second)
	mustOK(t, snapshot.SetObjectFlag(parent, FlagInvalid, true))
	check(snapshot, false, parent)
}

func BenchmarkAncestorsListReuse(b *testing.B) {
	s, ids := immutFixture(b, 21)
	for i, id := range ids[1:] {
		if ec := s.ChangeParents(id, ids[i:i+1]); ec != types.E_NONE {
			b.Fatal(ec)
		}
	}
	tx := s.DirectTxn()
	for b.Loop() {
		v, ec := tx.AncestorsList(ids[20], false, types.NewObj(ids[20]))
		if ec != types.E_NONE || v.Len() != 20 {
			b.Fatal(ec, v)
		}
	}
}

func TestChangeParentsRetainsOnlyPreOperationImage(t *testing.T) {
	s, ids := immutFixture(t, 4)
	child, shared, oldParent, newParent := ids[0], ids[1], ids[2], ids[3]
	mustOK(t, s.ChangeParents(child, []types.ObjID{shared, oldParent}))
	before := s.BeginSnapshot(0)
	defer before.Release()
	prior := s.load(shared)

	mustOK(t, s.ChangeParents(child, []types.ObjID{newParent, shared}))
	assertRelationshipHistory(t, s, shared, prior)
	after := s.BeginSnapshot(0)
	defer after.Release()
	mustOK(t, s.DirectTxn().SetObjectName(shared, "after reparent"))
	for _, sample := range []struct {
		tx      *StoreTxn
		parents []types.ObjID
	}{{before, []types.ObjID{shared, oldParent}}, {after, []types.ObjID{newParent, shared}}} {
		children, code := sample.tx.Children(shared)
		if code != types.E_NONE || !slices.Equal(children, []types.ObjID{child}) {
			t.Errorf("shared parent children = %v (%v), want [%v]", children, code, child)
		}
		parents, code := sample.tx.Parents(child)
		if code != types.E_NONE || !slices.Equal(parents, sample.parents) {
			t.Errorf("child parents = %v (%v), want %v", parents, code, sample.parents)
		}
	}
}

func TestRecycleRetainsOnlyPreOperationImages(t *testing.T) {
	s, ids := immutFixture(t, 4)
	target, parent, branch, leaf := ids[0], ids[1], ids[2], ids[3]
	mustOK(t, s.ChangeParents(target, []types.ObjID{parent}))
	mustOK(t, s.ChangeParents(branch, []types.ObjID{target}))
	mustOK(t, s.ChangeParents(leaf, []types.ObjID{target, branch}))
	// Reattach branch last so recycle reaches leaf directly, then reaches it
	// again when removing target's inherited slot through branch.
	mustOK(t, s.ChangeParents(branch, []types.ObjID{target}))
	tx := s.DirectTxn()
	mustOK(t, tx.MoveObject(target, parent, 0))
	mustOK(t, tx.MoveObject(leaf, target, 0))
	mustOK(t, tx.DefineProperty(target, "discarded", NewProperty(types.NewInt(13), 0, PropRead, false, true)))
	before := s.BeginSnapshot(0)
	defer before.Release()
	priorParent, priorLeaf := s.load(parent), s.load(leaf)

	if err := tx.RecycleLiveObject(target); err != nil {
		t.Fatal(err)
	}
	assertRelationshipHistory(t, s, parent, priorParent)
	assertRelationshipHistory(t, s, leaf, priorLeaf)
	after := s.BeginSnapshot(0)
	defer after.Release()
	mustOK(t, tx.SetObjectName(parent, "after recycle"))
	mustOK(t, tx.SetObjectName(leaf, "after recycle"))
	if children, code := before.Children(parent); code != types.E_NONE || !slices.Equal(children, []types.ObjID{target}) {
		t.Errorf("old parent children = %v (%v), want [%v]", children, code, target)
	}
	if children, code := after.Children(parent); code != types.E_NONE || !slices.Equal(children, []types.ObjID{leaf, branch}) {
		t.Errorf("new parent children = %v (%v), want [%v %v]", children, code, leaf, branch)
	}
	if at, code := before.Location(leaf); code != types.E_NONE || at != target {
		t.Errorf("old leaf location = %v (%v), want %v", at, code, target)
	}
	if at, code := after.Location(leaf); code != types.E_NONE || at != types.ObjNothing {
		t.Errorf("new leaf location = %v (%v), want nothing", at, code)
	}
	if _, code := before.FindProperty(leaf, "discarded"); code != types.E_NONE {
		t.Errorf("old inherited slot: %v", code)
	}
	if _, code := after.FindProperty(leaf, "discarded"); code != types.E_PROPNF {
		t.Errorf("new inherited slot: %v, want E_PROPNF", code)
	}
}

func assertRelationshipHistory(t *testing.T, s *Store, id types.ObjID, before *Object) {
	t.Helper()
	entries := s.historyHead(id).entries()
	if len(entries) != 1 {
		t.Errorf("object #%d retained %d images, want one pre-operation image", id, len(entries))
		return
	}
	if entries[0].obj != before || entries[0].ts != objectVersion(before) {
		t.Errorf("object #%d did not retain the original image at version %d", id, objectVersion(before))
	}
}

func TestAncestorsListAfterOwnRecycle(t *testing.T) {
	s := atomicityFixture(t, 1)
	id, ec := s.DirectTxn().CreateObject([]types.ObjID{0}, 0)
	requireNone(t, "create", ec)
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	_, ec = tx.AncestorsList(id, false, types.NewObj(id))
	requireNone(t, "ancestors", ec)
	if handled, ec := tx.RecycleObject(id); !handled || ec != types.E_NONE {
		t.Fatalf("recycle: %v %v", handled, ec)
	}
	if list, ec := tx.AncestorsList(id, false, types.NewObj(id)); ec != types.E_INVIND {
		t.Fatalf("ancestors of a recycled object: %v %v", list, ec)
	}
}

// A remembered HasAncestor answer always equals a new walk's, whatever the task
// did to the hierarchy in between, and leaves the same read marks.
func TestHasAncestorMemoMatchesWalk(t *testing.T) {
	hits := 0
	for seed := range uint64(300) {
		rng := rand.New(rand.NewPCG(seed, 1))
		s := atomicityFixture(t, 6)
		tx, plain := s.BeginSnapshot(0), s.BeginSnapshot(0)
		ids := []types.ObjID{0, 1, 2, 3, 4, 5, 99}
		pick := func() types.ObjID { return ids[len(ids)-1-rng.IntN(5)] } // recent ones, asked about often
		for step := range 150 {
			switch rng.IntN(24) {
			case 0:
				id, ec := tx.CreateObject([]types.ObjID{types.ObjID(rng.IntN(6))}, 0)
				if ec == types.E_NONE {
					ids = append(ids, id)
				}
				plain = nil
			case 1:
				if _, ec := tx.RecycleObject(pick()); ec == types.E_NONE {
					plain = nil
				}
			case 2:
				id, parent := pick(), pick()
				if id == parent || s.DirectTxn().HasAncestor(parent, id) || tx.FlushStagedToLive() != types.E_NONE {
					continue
				}
				plain = nil
				if s.ChangeParents(id, []types.ObjID{parent}) == types.E_NONE {
					tx.MarkLiveMutated()
					tx.AdoptLiveObject(id)
				}
			default:
				id, ancestor := pick(), pick()
				if tx.ancestry != nil {
					for _, slot := range tx.ancestry {
						if slot.known && slot.id == id && slot.ancestor == ancestor {
							hits++
						}
					}
				}
				got := tx.HasAncestor(id, ancestor)
				if want := tx.walkForAncestor(id, ancestor); got != want {
					t.Fatalf("seed %d step %d: #%d under #%d = %v, want %v", seed, step, id, ancestor, got, want)
				}
				if plain != nil {
					plain.walkForAncestor(id, ancestor)
				}
			}
			if plain != nil {
				if got, want := maps.Collect(tx.parentsReads.all), maps.Collect(plain.parentsReads.all); !maps.Equal(got, want) {
					t.Fatalf("seed %d step %d: parent reads %v, want %v", seed, step, got, want)
				}
			}
		}
		tx.Release()
	}
	if hits < 100 {
		t.Fatalf("only %d repeated questions", hits)
	}
}
