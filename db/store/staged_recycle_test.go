package store

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/MongooseMoo/barn/types"
)

// Recycling an object leaves the world Toast's bf_recycle does (objects.cc): the
// one that moving its contents to #-1, changing the parents of each of its
// children by itself, and recycling the then childless object leaves. Recycling
// shares work between the children that the separate changes cannot.
func TestRecycleMatchesSeparateParentChanges(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		shared, separate := NewStore(), NewStore()
		both := func(write func(*StoreTxn) types.ErrorCode) {
			if a, b := write(shared.DirectTxn()), write(separate.DirectTxn()); a != b {
				t.Fatalf("setup: %v and %v", a, b)
			}
		}
		count := types.ObjID(rapid.IntRange(3, 9).Draw(t, "objects"))
		object := rapid.Map(rapid.IntRange(0, int(count)-1), func(i int) types.ObjID { return types.ObjID(i) })
		for id := range count + types.ObjID(rapid.IntRange(0, 2).Draw(t, "anonymous objects")) {
			var parents []types.ObjID
			for parent := range min(id, count) {
				if rapid.Bool().Draw(t, "is parent") {
					parents = append(parents, parent)
				}
			}
			owner := types.ObjID(rapid.IntRange(0, 2).Draw(t, "owner"))
			both(func(tx *StoreTxn) types.ErrorCode {
				_, code := tx.CreateObject(parents, owner, id >= count)
				return code
			})
		}
		for i := range rapid.IntRange(0, 8).Draw(t, "definitions") {
			id, owner := object.Draw(t, "definer"), object.Draw(t, "property owner")
			perms := PropRead
			if rapid.Bool().Draw(t, "chown") {
				perms |= PropChown
			}
			both(func(tx *StoreTxn) types.ErrorCode {
				return tx.DefineProperty(id, fmt.Sprint("p", i), NewProperty(types.NewInt(int64(i)), owner, perms, false, true))
			})
			for range rapid.IntRange(0, 3).Draw(t, "changes") {
				id := object.Draw(t, "changed")
				if rapid.Bool().Draw(t, "value") {
					value := types.NewInt(rapid.Int64Range(10, 99).Draw(t, "new value"))
					both(func(tx *StoreTxn) types.ErrorCode { return tx.SetPropertyValue(id, fmt.Sprint("p", i), value) })
				} else {
					owner := object.Draw(t, "slot owner")
					both(func(tx *StoreTxn) types.ErrorCode { return tx.SetPropertyInfo(id, fmt.Sprint("p", i), &owner, nil) })
				}
			}
		}
		for range rapid.IntRange(0, 4).Draw(t, "moves") {
			what, where := object.Draw(t, "what"), object.Draw(t, "where")
			if what != where {
				both(func(tx *StoreTxn) types.ErrorCode { return tx.MoveObject(what, where, 0) })
			}
		}

		id := object.Draw(t, "recycled")
		if ec := shared.DirectTxn().RecycleObject(id, nil); ec != types.E_NONE {
			t.Skip("not a live numbered object")
		}
		tx := separate.BeginSnapshot(0)
		defer tx.Release()
		must := func(ec types.ErrorCode) {
			if ec != types.E_NONE {
				t.Fatal(ec)
			}
		}
		obj := tx.object(id)
		for _, content := range obj.contents.copyIDs() {
			must(tx.MoveObject(content, types.ObjNothing, 0))
		}
		for _, child := range append(obj.children.copyIDs(), obj.anonymousChildren.ids()...) {
			must(tx.ChangeParents(child, parentsAfterRecycle(tx.object(child).parents, id, obj.parents), nil))
		}
		must(tx.RecycleObject(id, nil))
		must(tx.Commit())
		if got, want := describeWorld(shared), describeWorld(separate); got != want {
			t.Fatalf("recycling #%d left\n%s\nwant\n%s", id, got, want)
		}
	})
}

func describeWorld(s *Store) string {
	var world strings.Builder
	describe := func(obj *Object) {
		fmt.Fprintln(&world, obj.id, obj.recycled, obj.owner, obj.location, obj.parents, obj.children.ids(), obj.anonymousChildren.ids(), obj.contents.ids())
		slots := maps.Collect(obj.properties.all())
		for _, name := range slices.Sorted(maps.Keys(slots)) {
			prop := slots[name]
			fmt.Fprintln(&world, "  ", name, prop.value, prop.owner, prop.perms, prop.clear, prop.defined)
		}
	}
	for id := range s.NextID() {
		describe(s.load(id))
	}
	for _, id := range s.AnonymousRecycleCandidates(map[types.ObjID]struct{}{}, 0) {
		describe(s.anonObjects.load(id))
	}
	return world.String()
}
