package store

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestReadOnlyTransactionSeesStableSnapshot(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	if errCode := store.DirectTxn().SetObjectName(0, "before"); errCode != types.E_NONE {
		t.Fatalf("SetObjectName before failed: %v", errCode)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "scratch", NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty failed: %v", errCode)
	}
	if _, errCode := store.AddVerb(0, NewVerb([]string{"look"}, 0, VerbRead|VerbExecute, VerbArgs{This: "none", Prep: "none", That: "none"}, []string{"return 1;"})); errCode != types.E_NONE {
		t.Fatalf("AddVerb failed: %v", errCode)
	}
	child, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject child failed: %v", errCode)
	}

	readTS := store.DirectTxn().ReadTimestamp()
	tx := store.BeginSnapshot(0)
	if tx.ReadTimestamp() != readTS {
		t.Fatalf("txn timestamp = %d, want %d", tx.ReadTimestamp(), readTS)
	}

	if errCode := store.DirectTxn().SetObjectName(0, "after"); errCode != types.E_NONE {
		t.Fatalf("SetObjectName after failed: %v", errCode)
	}
	if errCode := store.DirectTxn().SetPropertyValue(0, "scratch", types.NewInt(2)); errCode != types.E_NONE {
		t.Fatalf("SetPropertyValue after failed: %v", errCode)
	}
	if errCode := store.DirectTxn().SetVerbCode(0, "look", []string{"return 2;"}); errCode != types.E_NONE {
		t.Fatalf("SetVerbCode after failed: %v", errCode)
	}
	if _, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false); errCode != types.E_NONE {
		t.Fatalf("CreateObject second child failed: %v", errCode)
	}

	if got, errCode := tx.ObjectName(0); errCode != types.E_NONE || got != "before" {
		t.Fatalf("txn ObjectName = %q err=%v, want before", got, errCode)
	}
	prop, errCode := tx.FindProperty(0, "scratch")
	if errCode != types.E_NONE {
		t.Fatalf("txn FindProperty failed: %v", errCode)
	}
	if got := prop.Value.Int(); got != 1 {
		t.Fatalf("txn property value = %d, want 1", got)
	}
	verb, _, err := tx.FindVerb(0, "look")
	if err != nil {
		t.Fatalf("txn FindVerb failed: %v", err)
	}
	if len(verb.Code) != 1 || verb.Code[0] != "return 1;" {
		t.Fatalf("txn verb code = %#v, want original code", verb.Code)
	}
	children, errCode := tx.Children(0)
	if errCode != types.E_NONE {
		t.Fatalf("txn Children failed: %v", errCode)
	}
	if len(children) != 1 || children[0] != child {
		t.Fatalf("txn children = %#v, want only child #%d", children, child)
	}

	if got, errCode := store.DirectTxn().ObjectName(0); errCode != types.E_NONE || got != "after" {
		t.Fatalf("live ObjectName = %q err=%v, want after", got, errCode)
	}
	if nextTS := store.DirectTxn().ReadTimestamp(); nextTS <= readTS {
		t.Fatalf("store timestamp after writes = %d, want > %d", nextTS, readTS)
	}
}

func TestTransactionStartedAfterAnonymousRecycleSeesRecycledObject(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	anon, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, true)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject anonymous failed: %v", errCode)
	}
	if err := store.Recycle(anon); err != nil {
		t.Fatalf("Recycle anonymous failed: %v", err)
	}

	tx := store.BeginSnapshot(0)
	defer tx.Release()
	if tx.Valid(anon) {
		t.Fatal("post-recycle transaction reports anonymous object valid")
	}
	if errCode := tx.ObjectExists(anon); errCode != types.E_INVARG {
		t.Fatalf("ObjectExists(recycled anonymous) = %v, want E_INVARG", errCode)
	}
}

func TestReadOnlyTransactionClonesReturnedContainers(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	child, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject child failed: %v", errCode)
	}

	tx := store.BeginSnapshot(0)
	children, errCode := tx.Children(0)
	if errCode != types.E_NONE {
		t.Fatalf("txn Children failed: %v", errCode)
	}
	children[0] = 99

	again, errCode := tx.Children(0)
	if errCode != types.E_NONE {
		t.Fatalf("txn Children second read failed: %v", errCode)
	}
	if len(again) != 1 || again[0] != child {
		t.Fatalf("mutating returned children changed txn snapshot: %#v", again)
	}
}

func TestReadOnlyTransactionLoadsObjectsLazily(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	if _, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false); errCode != types.E_NONE {
		t.Fatalf("CreateObject failed: %v", errCode)
	}

	tx := store.BeginSnapshot(0)
	if got := tx.objects.len(); got != 0 {
		t.Fatalf("BeginSnapshot cached %d objects, want 0", got)
	}
	if _, errCode := tx.ObjectName(0); errCode != types.E_NONE {
		t.Fatalf("ObjectName failed: %v", errCode)
	}
	if got := tx.objects.len(); got != 1 {
		t.Fatalf("after one object read cached %d objects, want 1", got)
	}
	if _, errCode := tx.Children(0); errCode != types.E_NONE {
		t.Fatalf("Children failed: %v", errCode)
	}
	if got := tx.objects.len(); got != 1 {
		t.Fatalf("relationship read cached %d objects, want still 1", got)
	}
}

func TestTransactionChildrenTracksRelationshipRead(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	if _, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false); errCode != types.E_NONE {
		t.Fatalf("CreateObject failed: %v", errCode)
	}

	tx := store.BeginSnapshot(0)
	if _, errCode := tx.Children(0); errCode != types.E_NONE {
		t.Fatalf("Children failed: %v", errCode)
	}

	live := store.load(0)
	if got := tx.relationshipReads.value(0); got != live.relationshipVersion {
		t.Fatalf("relationship read version = %d, want %d", got, live.relationshipVersion)
	}
}

func TestHasAncestorWalksMultipleInheritanceAndTracksReads(t *testing.T) {
	store := NewStore()
	// #0 root; #1 and #2 under it; #3 under both; #4 unrelated; #5.. a chain
	// under #3 longer than the walk's inline queue.
	const last = types.ObjID(5 + 2*ancestorWalkInline)
	for id := types.ObjID(0); id <= last; id++ {
		if err := store.Add(NewObject(id, 0)); err != nil {
			t.Fatalf("Add #%d failed: %v", id, err)
		}
	}
	parents := map[types.ObjID][]types.ObjID{1: {0}, 2: {0}, 3: {1, 2}}
	for id := types.ObjID(5); id <= last; id++ {
		parents[id] = []types.ObjID{id - 1}
	}
	parents[5] = []types.ObjID{3}
	for id := types.ObjID(1); id <= last; id++ {
		if p := parents[id]; p != nil {
			if errCode := store.ChangeParents(id, p); errCode != types.E_NONE {
				t.Fatalf("ChangeParents #%d failed: %v", id, errCode)
			}
		}
	}

	cases := []struct {
		obj, ancestor types.ObjID
		want          bool
	}{
		{3, 3, true}, {3, 1, true}, {3, 2, true}, {3, 0, true},
		{3, 4, false}, {0, 3, false}, {4, 0, false},
		{last, 0, true}, {last, 2, true}, {last, 4, false},
		{3, last + 1, false}, {last + 1, 0, false},
	}
	for _, tc := range cases {
		tx := store.BeginSnapshot(0)
		if got := tx.HasAncestor(tc.obj, tc.ancestor); got != tc.want {
			t.Errorf("snapshot HasAncestor(#%d, #%d) = %v, want %v", tc.obj, tc.ancestor, got, tc.want)
		}
		tx.Release()
		if got := store.DirectTxn().HasAncestor(tc.obj, tc.ancestor); got != tc.want {
			t.Errorf("direct HasAncestor(#%d, #%d) = %v, want %v", tc.obj, tc.ancestor, got, tc.want)
		}
	}

	// A hit reads the parents of every object walked before the ancestor turned
	// up, and not the ancestor's own.
	tx := store.BeginSnapshot(0)
	defer tx.Release()
	if !tx.HasAncestor(3, 0) {
		t.Fatal("HasAncestor(#3, #0) = false, want true")
	}
	for _, id := range []types.ObjID{3, 1, 2} {
		if _, ok := tx.parentsReads.get(id); !ok {
			t.Errorf("walk did not record a parents read of #%d", id)
		}
	}
	if got := tx.parentsReads.len(); got != 3 {
		t.Errorf("walk recorded %d parents reads, want 3", got)
	}
}

func TestParentsReadIgnoresChildCreationAndMove(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	live := store.DirectTxn()
	proto, ec := live.CreateObject([]types.ObjID{0}, 0)
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	inst, ec := live.CreateObject([]types.ObjID{proto}, 0)
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	room, ec := live.CreateObject([]types.ObjID{0}, 0)
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := live.DefineProperty(0, "marker", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); ec != types.E_NONE {
		t.Fatal(ec)
	}

	// Reading HasAncestor(inst, 0) must not conflict when another transaction
	// creates a sibling child under proto or moves an object into proto.
	tx := store.BeginSnapshot(0)
	defer tx.Release()
	if !tx.HasAncestor(inst, 0) {
		t.Fatal("HasAncestor(inst, 0) = false, want true")
	}
	if ec := tx.SetPropertyValue(0, "marker", types.NewInt(1)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	sibling, ec := live.CreateObject([]types.ObjID{proto}, 0)
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := live.MoveObject(sibling, room, 0); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := tx.Commit(); ec != types.E_NONE {
		t.Fatalf("HasAncestor conflicted with concurrent child create/move: %v %+v", ec, tx.Conflicts())
	}

	// Changing proto's parents MUST still invalidate HasAncestor(inst, 0).
	tx2 := store.BeginSnapshot(0)
	defer tx2.Release()
	if !tx2.HasAncestor(inst, 0) {
		t.Fatal("HasAncestor(inst, 0) = false, want true")
	}
	if ec := tx2.SetPropertyValue(0, "marker", types.NewInt(2)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := store.ChangeParents(proto, nil); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := tx2.Commit(); ec != types.E_INVARG || !tx2.ValidationFailed() {
		t.Fatalf("HasAncestor missed concurrent SetParents: %v", ec)
	}
}

func TestHierarchyWalkOrderAndRelationshipReads(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	live := store.DirectTxn()
	create := func(parents ...types.ObjID) types.ObjID {
		t.Helper()
		id, code := live.CreateObject(parents, 0)
		if code != types.E_NONE {
			t.Fatal(code)
		}
		return id
	}
	left, right := create(0), create(0)
	wantDescendants := []types.ObjID{0, left}
	for range ancestorWalkInline {
		wantDescendants = append(wantDescendants, create(left))
	}
	diamond := create(right, left)
	wantDescendants = append(wantDescendants, diamond, right)

	t.Run("ancestors", func(t *testing.T) {
		tx := store.BeginSnapshot(0)
		defer tx.Release()
		want := []types.ObjID{right, 0, left}
		got, code := tx.Ancestors(diamond, false)
		if code != types.E_NONE || !slices.Equal(got, want) {
			t.Fatalf("Ancestors = %v, %v, want %v", got, code, want)
		}
		if tx.parentsReads.len() != len(want)+1 {
			t.Fatalf("unexpected parents reads: %v", tx.parentsReads)
		}
		for _, id := range append(want, diamond) {
			if _, ok := tx.parentsReads.get(id); !ok {
				t.Errorf("missing parents read of #%d", id)
			}
		}
	})

	t.Run("descendants", func(t *testing.T) {
		tx := store.BeginSnapshot(0)
		defer tx.Release()
		// The diamond's first encounter is through left, before right.
		got, code := tx.Descendants(0, true)
		if code != types.E_NONE || !slices.Equal(got, wantDescendants) {
			t.Fatalf("Descendants = %v, %v, want %v", got, code, wantDescendants)
		}
		if tx.relationshipReads.len() != len(wantDescendants) {
			t.Fatalf("unexpected relationship reads: %v", tx.relationshipReads)
		}
		for _, id := range wantDescendants {
			if _, ok := tx.relationshipReads.get(id); !ok {
				t.Errorf("missing relationship read of #%d", id)
			}
		}
	})

	if got, code := live.Ancestors(0, false); code != types.E_NONE || got == nil || len(got) != 0 {
		t.Errorf("Ancestors at parentless root = %v, %v, want empty list", got, code)
	}
	if got, code := live.Descendants(diamond+1, false); got != nil || code != types.E_INVIND {
		t.Errorf("Descendants of missing object = %v, %v, want nil, E_INVIND", got, code)
	}
}

func TestTransactionRelationshipReadInvalidatesCommit(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "a", NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty failed: %v", errCode)
	}

	tx := store.BeginSnapshot(0)
	if _, errCode := tx.Children(0); errCode != types.E_NONE {
		t.Fatalf("Children failed: %v", errCode)
	}
	if errCode := tx.SetPropertyValue(0, "a", types.NewInt(2)); errCode != types.E_NONE {
		t.Fatalf("SetPropertyValue failed: %v", errCode)
	}
	if _, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false); errCode != types.E_NONE {
		t.Fatalf("CreateObject failed: %v", errCode)
	}

	if errCode := tx.Commit(); errCode != types.E_INVARG {
		t.Fatalf("Commit = %v, want E_INVARG conflict", errCode)
	}
	if !tx.ValidationFailed() {
		t.Fatalf("transaction did not record validation failure")
	}
	value, errCode := store.DirectTxn().PropertyValue(0, "a")
	if errCode != types.E_NONE {
		t.Fatalf("PropertyValue failed: %v", errCode)
	}
	if got := value.Int(); got != 1 {
		t.Fatalf("property a = %d, want unchanged value 1", got)
	}
}

func TestTransactionAdoptLiveRelationshipsSeesMove(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	obj, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject obj failed: %v", errCode)
	}
	oldLocation, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject old location failed: %v", errCode)
	}
	newLocation, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject new location failed: %v", errCode)
	}
	if errCode := store.DirectTxn().MoveObject(obj, oldLocation, 0); errCode != types.E_NONE {
		t.Fatalf("initial MoveObject failed: %v", errCode)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "a", NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty failed: %v", errCode)
	}

	tx := store.BeginSnapshot(0)
	if _, errCode := tx.Location(obj); errCode != types.E_NONE {
		t.Fatalf("tx Location obj failed: %v", errCode)
	}
	if _, errCode := tx.Contents(oldLocation); errCode != types.E_NONE {
		t.Fatalf("tx Contents old location failed: %v", errCode)
	}
	if errCode := store.DirectTxn().MoveObject(obj, newLocation, 0); errCode != types.E_NONE {
		t.Fatalf("live MoveObject failed: %v", errCode)
	}
	if errCode := tx.AdoptLiveRelationships(obj, oldLocation, newLocation); errCode != types.E_NONE {
		t.Fatalf("AdoptLiveRelationships failed: %v", errCode)
	}
	location, errCode := tx.Location(obj)
	if errCode != types.E_NONE {
		t.Fatalf("tx Location after adopt failed: %v", errCode)
	}
	if location != newLocation {
		t.Fatalf("tx Location after adopt = #%d, want #%d", location, newLocation)
	}
	lastMove, _ := tx.LastMove(obj)
	if source, _ := lastMove.MapGet(types.NewStr("source")); source.ID() != oldLocation {
		t.Fatalf("tx LastMove after adopt = %v, want source #%d", lastMove, oldLocation)
	}
	if errCode := tx.SetPropertyValue(0, "a", types.NewInt(2)); errCode != types.E_NONE {
		t.Fatalf("SetPropertyValue failed: %v", errCode)
	}
	if errCode := tx.Commit(); errCode != types.E_NONE {
		t.Fatalf("Commit failed: %v", errCode)
	}
}

func TestTransactionAdoptLiveRelationshipsSeesCreatedChild(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "a", NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty failed: %v", errCode)
	}

	tx := store.BeginSnapshot(0)
	children, errCode := tx.Children(0)
	if errCode != types.E_NONE {
		t.Fatalf("tx Children before create failed: %v", errCode)
	}
	if len(children) != 0 {
		t.Fatalf("tx Children before create = %#v, want empty", children)
	}

	child, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject child failed: %v", errCode)
	}
	if errCode := tx.AdoptLiveObject(child); errCode != types.E_NONE {
		t.Fatalf("AdoptLiveObject failed: %v", errCode)
	}
	if errCode := tx.AdoptLiveRelationships(child, 0); errCode != types.E_NONE {
		t.Fatalf("AdoptLiveRelationships failed: %v", errCode)
	}

	children, errCode = tx.Children(0)
	if errCode != types.E_NONE {
		t.Fatalf("tx Children after create failed: %v", errCode)
	}
	if len(children) != 1 || children[0] != child {
		t.Fatalf("tx Children after create = %#v, want child #%d", children, child)
	}
	if errCode := tx.SetPropertyValue(0, "a", types.NewInt(2)); errCode != types.E_NONE {
		t.Fatalf("SetPropertyValue failed: %v", errCode)
	}
	if errCode := tx.Commit(); errCode != types.E_NONE {
		t.Fatalf("Commit failed: %v", errCode)
	}
}

func TestTransactionAdoptLiveRelationshipsSeesChangedParents(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	obj, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject obj failed: %v", errCode)
	}
	newParent, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject new parent failed: %v", errCode)
	}

	tx := store.BeginSnapshot(0)
	if _, errCode := tx.Parents(obj); errCode != types.E_NONE {
		t.Fatalf("tx Parents before change failed: %v", errCode)
	}
	if _, errCode := tx.Children(0); errCode != types.E_NONE {
		t.Fatalf("tx Children old parent before change failed: %v", errCode)
	}
	if errCode := store.ChangeParents(obj, []types.ObjID{newParent}); errCode != types.E_NONE {
		t.Fatalf("ChangeParents failed: %v", errCode)
	}
	if errCode := tx.AdoptLiveRelationships(obj, 0, newParent); errCode != types.E_NONE {
		t.Fatalf("AdoptLiveRelationships failed: %v", errCode)
	}

	parents, errCode := tx.Parents(obj)
	if errCode != types.E_NONE {
		t.Fatalf("tx Parents after change failed: %v", errCode)
	}
	if len(parents) != 1 || parents[0] != newParent {
		t.Fatalf("tx Parents after change = %#v, want #%d", parents, newParent)
	}
	oldChildren, errCode := tx.Children(0)
	if errCode != types.E_NONE {
		t.Fatalf("tx Children old parent after change failed: %v", errCode)
	}
	if len(oldChildren) != 1 || oldChildren[0] != newParent {
		t.Fatalf("tx old parent children = %#v, want only new parent #%d", oldChildren, newParent)
	}
	newChildren, errCode := tx.Children(newParent)
	if errCode != types.E_NONE {
		t.Fatalf("tx Children new parent after change failed: %v", errCode)
	}
	if len(newChildren) != 1 || newChildren[0] != obj {
		t.Fatalf("tx new parent children = %#v, want object #%d", newChildren, obj)
	}
}

func TestTransactionAdoptLiveRelationshipsRefreshesAnonymousChildAfterRenumber(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	freeID, errCode := store.DirectTxn().CreateObject(nil, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject free slot failed: %v", errCode)
	}
	if err := store.Recycle(freeID); err != nil {
		t.Fatalf("Recycle free slot failed: %v", err)
	}
	parent, errCode := store.DirectTxn().CreateObject(nil, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject parent failed: %v", errCode)
	}
	anon, errCode := store.DirectTxn().CreateObject([]types.ObjID{parent}, 0, true)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject anonymous child failed: %v", errCode)
	}

	tx := store.BeginSnapshot(0)
	if errCode := tx.DefineProperty(parent, "xyz", NewProperty(types.NewInt(1), 0, PropRead, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty parent failed: %v", errCode)
	}
	children, errCode := tx.AnonymousChildren(parent)
	if errCode != types.E_NONE {
		t.Fatalf("AnonymousChildren before renumber failed: %v", errCode)
	}
	if len(children) != 1 || children[0] != anon {
		t.Fatalf("AnonymousChildren before renumber = %#v, want anonymous child #%d", children, anon)
	}
	if _, errCode := tx.Parents(anon); errCode != types.E_NONE {
		t.Fatalf("Parents anonymous before renumber failed: %v", errCode)
	}

	if err := store.Renumber(parent, freeID); err != nil {
		t.Fatalf("Renumber failed: %v", err)
	}
	tx.MoveStagedObjectWrites(parent, freeID)
	tx.ForgetObject(parent)
	if errCode := tx.AdoptLiveObject(freeID); errCode != types.E_NONE {
		t.Fatalf("AdoptLiveObject renumbered parent failed: %v", errCode)
	}
	tx.ApplyStagedObjectWrites(freeID)
	if errCode := tx.AdoptLiveRelationships(freeID, anon); errCode != types.E_NONE {
		t.Fatalf("AdoptLiveRelationships failed: %v", errCode)
	}

	parents, errCode := tx.Parents(anon)
	if errCode != types.E_NONE {
		t.Fatalf("Parents anonymous after renumber failed: %v", errCode)
	}
	if len(parents) != 1 || parents[0] != freeID {
		t.Fatalf("Parents anonymous after renumber = %#v, want #%d", parents, freeID)
	}
	value, errCode := tx.PropertyValue(anon, "xyz")
	if errCode != types.E_NONE {
		t.Fatalf("PropertyValue anonymous after renumber failed: %v", errCode)
	}
	if got := value.Int(); got != 1 {
		t.Fatalf("PropertyValue anonymous after renumber = %d, want 1", got)
	}
}

func TestTransactionRenumberLeavesOldObjectIDInvalid(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	freeID, errCode := store.DirectTxn().CreateObject(nil, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject free slot failed: %v", errCode)
	}
	if err := store.Recycle(freeID); err != nil {
		t.Fatalf("Recycle free slot failed: %v", err)
	}
	oldID, errCode := store.DirectTxn().CreateObject(nil, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject renumber source failed: %v", errCode)
	}
	if _, errCode := store.AddVerb(oldID, NewVerb([]string{"test"}, 0, VerbRead|VerbExecute, VerbArgs{This: "none", Prep: "none", That: "none"}, []string{"return \"test\";"})); errCode != types.E_NONE {
		t.Fatalf("AddVerb failed: %v", errCode)
	}

	before := store.BeginSnapshot(0)
	if !before.Valid(oldID) {
		t.Fatalf("pre-renumber transaction Valid(%d) = false, want true", oldID)
	}
	if before.Valid(freeID) {
		t.Fatalf("pre-renumber transaction Valid(%d) = true, want false for recycled target", freeID)
	}

	if err := store.Renumber(oldID, freeID); err != nil {
		t.Fatalf("Renumber failed: %v", err)
	}

	if !before.Valid(oldID) {
		t.Fatalf("pre-renumber transaction Valid(%d) after renumber = false, want snapshot true", oldID)
	}
	if before.Valid(freeID) {
		t.Fatalf("pre-renumber transaction Valid(%d) after renumber = true, want snapshot false", freeID)
	}
	if _, _, err := before.FindVerb(oldID, "test"); err != nil {
		t.Fatalf("pre-renumber transaction FindVerb old id failed: %v", err)
	}

	after := store.BeginSnapshot(0)
	if after.Valid(oldID) {
		t.Fatalf("post-renumber transaction Valid(%d) = true, want false", oldID)
	}
	if !after.Valid(freeID) {
		t.Fatalf("post-renumber transaction Valid(%d) = false, want true", freeID)
	}
	if _, _, err := after.FindVerb(oldID, "test"); err == nil {
		t.Fatalf("post-renumber transaction FindVerb old id succeeded, want invalid object")
	}
	if _, _, err := after.FindVerb(freeID, "test"); err != nil {
		t.Fatalf("post-renumber transaction FindVerb new id failed: %v", err)
	}
}

func TestTransactionDisjointPropertyWritesBothCommit(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "a", NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty a failed: %v", errCode)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "b", NewProperty(types.NewInt(10), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty b failed: %v", errCode)
	}

	txA := store.BeginSnapshot(0)
	txB := store.BeginSnapshot(0)
	if errCode := txA.SetPropertyValue(0, "a", types.NewInt(2)); errCode != types.E_NONE {
		t.Fatalf("txA SetPropertyValue failed: %v", errCode)
	}
	if errCode := txB.SetPropertyValue(0, "b", types.NewInt(20)); errCode != types.E_NONE {
		t.Fatalf("txB SetPropertyValue failed: %v", errCode)
	}

	if errCode := txA.Commit(); errCode != types.E_NONE {
		t.Fatalf("txA Commit failed: %v", errCode)
	}
	if errCode := txB.Commit(); errCode != types.E_NONE {
		t.Fatalf("txB Commit failed: %v", errCode)
	}

	a, errCode := store.DirectTxn().PropertyValue(0, "a")
	if errCode != types.E_NONE {
		t.Fatalf("PropertyValue a failed: %v", errCode)
	}
	if got := a.Int(); got != 2 {
		t.Fatalf("a = %d, want 2", got)
	}
	b, errCode := store.DirectTxn().PropertyValue(0, "b")
	if errCode != types.E_NONE {
		t.Fatalf("PropertyValue b failed: %v", errCode)
	}
	if got := b.Int(); got != 20 {
		t.Fatalf("b = %d, want 20", got)
	}
}

func TestTransactionSamePropertyWriteConflicts(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "a", NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty failed: %v", errCode)
	}

	first := store.BeginSnapshot(0)
	second := store.BeginSnapshot(0)
	if errCode := first.SetPropertyValue(0, "a", types.NewInt(2)); errCode != types.E_NONE {
		t.Fatalf("first SetPropertyValue failed: %v", errCode)
	}
	if errCode := second.SetPropertyValue(0, "a", types.NewInt(3)); errCode != types.E_NONE {
		t.Fatalf("second SetPropertyValue failed: %v", errCode)
	}

	if errCode := first.Commit(); errCode != types.E_NONE {
		t.Fatalf("first Commit failed: %v", errCode)
	}
	if errCode := second.Commit(); errCode != types.E_INVARG {
		t.Fatalf("second Commit = %v, want E_INVARG conflict", errCode)
	}
	if !second.ValidationFailed() {
		t.Fatalf("second transaction did not record validation failure")
	}

	a, errCode := store.DirectTxn().PropertyValue(0, "a")
	if errCode != types.E_NONE {
		t.Fatalf("PropertyValue failed: %v", errCode)
	}
	if got := a.Int(); got != 2 {
		t.Fatalf("a = %d, want first writer value 2", got)
	}
}

func TestTransactionSetPropertyInfoStagesUntilCommit(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "a", NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty failed: %v", errCode)
	}

	tx := store.BeginSnapshot(0)
	newOwner := types.ObjID(7)
	newPerms := PropRead
	if errCode := tx.SetPropertyInfo(0, "a", &newOwner, &newPerms); errCode != types.E_NONE {
		t.Fatalf("SetPropertyInfo failed: %v", errCode)
	}

	txProp, ok, errCode := tx.LocalProperty(0, "a")
	if errCode != types.E_NONE || !ok {
		t.Fatalf("tx LocalProperty ok=%v err=%v, want local property", ok, errCode)
	}
	if txProp.Owner != newOwner || txProp.Perms != newPerms {
		t.Fatalf("tx property info owner=%d perms=%v, want owner=%d perms=%v", txProp.Owner, txProp.Perms, newOwner, newPerms)
	}
	liveProp, ok, errCode := store.DirectTxn().LocalProperty(0, "a")
	if errCode != types.E_NONE || !ok {
		t.Fatalf("live LocalProperty ok=%v err=%v, want local property", ok, errCode)
	}
	if liveProp.Owner == newOwner || liveProp.Perms == newPerms {
		t.Fatalf("live property info changed before commit: owner=%d perms=%v", liveProp.Owner, liveProp.Perms)
	}

	if errCode := tx.Commit(); errCode != types.E_NONE {
		t.Fatalf("Commit failed: %v", errCode)
	}
	liveProp, ok, errCode = store.DirectTxn().LocalProperty(0, "a")
	if errCode != types.E_NONE || !ok {
		t.Fatalf("live LocalProperty after commit ok=%v err=%v, want local property", ok, errCode)
	}
	if liveProp.Owner != newOwner || liveProp.Perms != newPerms {
		t.Fatalf("live property info owner=%d perms=%v, want owner=%d perms=%v", liveProp.Owner, liveProp.Perms, newOwner, newPerms)
	}
}

func TestTransactionPropertyInfoConflictsWithValueWrite(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "a", NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty failed: %v", errCode)
	}

	infoTx := store.BeginSnapshot(0)
	valueTx := store.BeginSnapshot(0)
	newPerms := PropRead
	if errCode := infoTx.SetPropertyInfo(0, "a", nil, &newPerms); errCode != types.E_NONE {
		t.Fatalf("infoTx SetPropertyInfo failed: %v", errCode)
	}
	if errCode := valueTx.SetPropertyValue(0, "a", types.NewInt(2)); errCode != types.E_NONE {
		t.Fatalf("valueTx SetPropertyValue failed: %v", errCode)
	}

	if errCode := infoTx.Commit(); errCode != types.E_NONE {
		t.Fatalf("infoTx Commit failed: %v", errCode)
	}
	if errCode := valueTx.Commit(); errCode != types.E_INVARG {
		t.Fatalf("valueTx Commit = %v, want E_INVARG conflict", errCode)
	}
	if !valueTx.ValidationFailed() {
		t.Fatalf("valueTx did not record validation failure")
	}

	value, errCode := store.DirectTxn().PropertyValue(0, "a")
	if errCode != types.E_NONE {
		t.Fatalf("PropertyValue failed: %v", errCode)
	}
	if got := value.Int(); got != 1 {
		t.Fatalf("property a = %d, want unchanged value 1", got)
	}
	prop, ok, errCode := store.DirectTxn().LocalProperty(0, "a")
	if errCode != types.E_NONE || !ok {
		t.Fatalf("LocalProperty ok=%v err=%v, want local property", ok, errCode)
	}
	if prop.Perms != newPerms {
		t.Fatalf("property perms = %v, want %v", prop.Perms, newPerms)
	}
}

func TestTransactionClearPropertyOverrideStagesUntilCommit(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "a", NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty failed: %v", errCode)
	}
	child, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject failed: %v", errCode)
	}
	if errCode := store.DirectTxn().SetPropertyValue(child, "a", types.NewInt(2)); errCode != types.E_NONE {
		t.Fatalf("SetPropertyValue override failed: %v", errCode)
	}
	owner, perms := types.ObjID(7), PropRead
	if ec := store.DirectTxn().SetPropertyInfo(child, "a", &owner, &perms); ec != types.E_NONE {
		t.Fatal(ec)
	}

	tx := store.BeginSnapshot(0)
	if errCode := tx.ClearPropertyOverride(child, "a"); errCode != types.E_NONE {
		t.Fatalf("ClearPropertyOverride failed: %v", errCode)
	}
	if prop, found, ec := tx.LocalProperty(child, "a"); ec != types.E_NONE || !found || !prop.Clear || prop.Owner != owner || prop.Perms != perms {
		t.Fatalf("clear lost transaction metadata: %+v found=%v error=%v", prop, found, ec)
	}
	txValue, errCode := tx.PropertyValue(child, "a")
	if errCode != types.E_NONE {
		t.Fatalf("tx PropertyValue failed: %v", errCode)
	}
	if got := txValue.Int(); got != 1 {
		t.Fatalf("tx property value = %d, want inherited value 1", got)
	}
	liveValue, errCode := store.DirectTxn().PropertyValue(child, "a")
	if errCode != types.E_NONE {
		t.Fatalf("live PropertyValue failed: %v", errCode)
	}
	if got := liveValue.Int(); got != 2 {
		t.Fatalf("live property value before commit = %d, want local override 2", got)
	}

	if errCode := tx.Commit(); errCode != types.E_NONE {
		t.Fatalf("Commit failed: %v", errCode)
	}
	if prop, found, ec := store.DirectTxn().LocalProperty(child, "a"); ec != types.E_NONE || !found || !prop.Clear || prop.Owner != owner || prop.Perms != perms {
		t.Fatalf("clear lost committed metadata: %+v found=%v error=%v", prop, found, ec)
	}
	liveValue, errCode = store.DirectTxn().PropertyValue(child, "a")
	if errCode != types.E_NONE {
		t.Fatalf("live PropertyValue after commit failed: %v", errCode)
	}
	if got := liveValue.Int(); got != 1 {
		t.Fatalf("live property value after commit = %d, want inherited value 1", got)
	}
}

func TestTransactionClearPropertyOverrideConflictsWithValueWrite(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "a", NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty failed: %v", errCode)
	}
	child, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject failed: %v", errCode)
	}
	if errCode := store.DirectTxn().SetPropertyValue(child, "a", types.NewInt(2)); errCode != types.E_NONE {
		t.Fatalf("SetPropertyValue override failed: %v", errCode)
	}

	clearTx := store.BeginSnapshot(0)
	valueTx := store.BeginSnapshot(0)
	if errCode := clearTx.ClearPropertyOverride(child, "a"); errCode != types.E_NONE {
		t.Fatalf("clearTx ClearPropertyOverride failed: %v", errCode)
	}
	if errCode := valueTx.SetPropertyValue(child, "a", types.NewInt(3)); errCode != types.E_NONE {
		t.Fatalf("valueTx SetPropertyValue failed: %v", errCode)
	}

	if errCode := clearTx.Commit(); errCode != types.E_NONE {
		t.Fatalf("clearTx Commit failed: %v", errCode)
	}
	if errCode := valueTx.Commit(); errCode != types.E_INVARG {
		t.Fatalf("valueTx Commit = %v, want E_INVARG conflict", errCode)
	}
	if !valueTx.ValidationFailed() {
		t.Fatalf("valueTx did not record validation failure")
	}
	liveValue, errCode := store.DirectTxn().PropertyValue(child, "a")
	if errCode != types.E_NONE {
		t.Fatalf("live PropertyValue failed: %v", errCode)
	}
	if got := liveValue.Int(); got != 1 {
		t.Fatalf("live property value = %d, want inherited value 1", got)
	}
}

func TestTransactionDefinePropertyStagesAndPropagatesOnCommit(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	child, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject failed: %v", errCode)
	}

	tx := store.BeginSnapshot(0)
	prop := NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)
	if errCode := tx.DefineProperty(0, "a", prop); errCode != types.E_NONE {
		t.Fatalf("DefineProperty failed: %v", errCode)
	}
	txRoot, ok, errCode := tx.LocalProperty(0, "a")
	if errCode != types.E_NONE || !ok {
		t.Fatalf("tx root LocalProperty ok=%v err=%v, want local property", ok, errCode)
	}
	if !txRoot.Defined || txRoot.Clear {
		t.Fatalf("tx root property defined=%v clear=%v, want defined local value", txRoot.Defined, txRoot.Clear)
	}
	txChild, ok, errCode := tx.LocalProperty(child, "a")
	if errCode != types.E_NONE || !ok {
		t.Fatalf("tx child LocalProperty ok=%v err=%v, want inherited slot", ok, errCode)
	}
	if txChild.Defined || !txChild.Clear {
		t.Fatalf("tx child property defined=%v clear=%v, want inherited clear slot", txChild.Defined, txChild.Clear)
	}
	if _, errCode := store.DirectTxn().FindProperty(0, "a"); errCode != types.E_PROPNF {
		t.Fatalf("live FindProperty before commit = %v, want E_PROPNF", errCode)
	}

	if errCode := tx.Commit(); errCode != types.E_NONE {
		t.Fatalf("Commit failed: %v", errCode)
	}
	rootProp, ok, errCode := store.DirectTxn().LocalProperty(0, "a")
	if errCode != types.E_NONE || !ok {
		t.Fatalf("live root LocalProperty ok=%v err=%v, want local property", ok, errCode)
	}
	if !rootProp.Defined || rootProp.Clear {
		t.Fatalf("live root property defined=%v clear=%v, want defined local value", rootProp.Defined, rootProp.Clear)
	}
	childProp, ok, errCode := store.DirectTxn().LocalProperty(child, "a")
	if errCode != types.E_NONE || !ok {
		t.Fatalf("live child LocalProperty ok=%v err=%v, want inherited slot", ok, errCode)
	}
	if childProp.Defined || !childProp.Clear {
		t.Fatalf("live child property defined=%v clear=%v, want inherited clear slot", childProp.Defined, childProp.Clear)
	}
}

func TestTransactionPropertyDefinitionsCommitInInsertionOrder(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}

	tx := store.BeginSnapshot(0)
	defer tx.Release()
	want := make([]string, 64)
	for i := range want {
		want[i] = fmt.Sprintf("property_%02d", i)
		if errCode := tx.DefineProperty(0, want[i], NewProperty(types.NewInt(int64(i)), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
			t.Fatalf("DefineProperty %q failed: %v", want[i], errCode)
		}
	}

	staged, errCode := tx.DefinedPropertyNames(0)
	if errCode != types.E_NONE {
		t.Fatalf("staged DefinedPropertyNames failed: %v", errCode)
	}
	for i := range want {
		if staged[i] != want[i] {
			t.Fatalf("staged property %d = %q, want %q", i, staged[i], want[i])
		}
	}

	if errCode := tx.Commit(); errCode != types.E_NONE {
		t.Fatalf("Commit failed: %v", errCode)
	}
	committed, errCode := store.DirectTxn().DefinedPropertyNames(0)
	if errCode != types.E_NONE {
		t.Fatalf("committed DefinedPropertyNames failed: %v", errCode)
	}
	for i := range want {
		if committed[i] != want[i] {
			t.Fatalf("committed property %d = %q, want %q", i, committed[i], want[i])
		}
	}
}

func TestTransactionPropertyDefinitionDecentralizedCommitIgnoresCachedMissingObjects(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}

	tx := store.BeginSnapshot(0)
	defer tx.Release()
	if errCode := tx.ObjectExists(999); errCode != types.E_INVIND {
		t.Fatalf("ObjectExists missing object = %v, want E_INVIND", errCode)
	}
	if errCode := tx.DefineProperty(0, "kept", NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty failed: %v", errCode)
	}

	if errCode := tx.Commit(); errCode != types.E_NONE {
		t.Fatalf("Commit failed: %v", errCode)
	}
	if _, errCode := store.DirectTxn().FindProperty(0, "kept"); errCode != types.E_NONE {
		t.Fatalf("committed property lookup failed: %v", errCode)
	}
}

func TestTransactionPropertyDefinitionCoarseCommitIgnoresCachedMissingObjects(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}

	tx := store.BeginSnapshot(0)
	defer tx.Release()
	if errCode := tx.ObjectExists(999); errCode != types.E_INVIND {
		t.Fatalf("ObjectExists missing object = %v, want E_INVIND", errCode)
	}
	if errCode := tx.DefineProperty(0, "kept", NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty failed: %v", errCode)
	}
	tx.MarkLiveMutated()

	if errCode := tx.Commit(); errCode != types.E_NONE {
		t.Fatalf("Commit failed: %v", errCode)
	}
	if _, errCode := store.DirectTxn().FindProperty(0, "kept"); errCode != types.E_NONE {
		t.Fatalf("committed property lookup failed: %v", errCode)
	}
}

func TestTransactionDuplicateDefinedPropertySeesStagedDefinitions(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	left, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject left failed: %v", errCode)
	}
	right, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject right failed: %v", errCode)
	}

	tx := store.BeginSnapshot(0)
	if errCode := tx.DefineProperty(left, "foo", NewProperty(types.NewInt(1), left, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty left failed: %v", errCode)
	}
	if errCode := tx.DefineProperty(right, "FOO", NewProperty(types.NewInt(2), right, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty right failed: %v", errCode)
	}

	duplicate, errCode := tx.HasDuplicatePropertyInAncestry([]types.ObjID{left, right})
	if errCode != types.E_NONE {
		t.Fatalf("HasDuplicatePropertyInAncestry failed: %v", errCode)
	}
	if !duplicate {
		t.Fatalf("HasDuplicatePropertyInAncestry = false, want true")
	}
}

func TestTransactionTruthyPropertiesWithPrefixSeesStagedDefinitions(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}

	tx := store.BeginSnapshot(0)
	if errCode := tx.DefineProperty(0, "protect_length", NewProperty(types.NewInt(1), 0, PropRead, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty protect_length failed: %v", errCode)
	}
	if errCode := tx.DefineProperty(0, "protect_tostr", NewProperty(types.NewInt(0), 0, PropRead, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty protect_tostr failed: %v", errCode)
	}

	flags, errCode := tx.TruthyPropertiesWithPrefixInAncestry(0, "protect_")
	if errCode != types.E_NONE {
		t.Fatalf("TruthyPropertiesWithPrefixInAncestry failed: %v", errCode)
	}
	if !flags["length"] {
		t.Fatalf("protect_length not reported truthy: %#v", flags)
	}
	if flags["tostr"] {
		t.Fatalf("protect_tostr reported truthy despite false value: %#v", flags)
	}
}

func TestTransactionDefinedPropertyConflictSeesStagedDefinitions(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	obj, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject obj failed: %v", errCode)
	}
	parent, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject parent failed: %v", errCode)
	}

	tx := store.BeginSnapshot(0)
	if errCode := tx.DefineProperty(obj, "foo", NewProperty(types.NewInt(1), obj, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty obj failed: %v", errCode)
	}
	if errCode := tx.DefineProperty(parent, "FOO", NewProperty(types.NewInt(2), parent, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty parent failed: %v", errCode)
	}

	conflict, errCode := tx.HasDefinedPropertyConflictWithAncestry(obj, []types.ObjID{parent})
	if errCode != types.E_NONE {
		t.Fatalf("HasDefinedPropertyConflictWithAncestry failed: %v", errCode)
	}
	if !conflict {
		t.Fatalf("HasDefinedPropertyConflictWithAncestry = false, want true")
	}
}

func TestTransactionChparentDescendantConflictSeesStagedDefinitions(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	child, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject child failed: %v", errCode)
	}
	parent, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject parent failed: %v", errCode)
	}
	newParent, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject newParent failed: %v", errCode)
	}

	tx := store.BeginSnapshot(0)
	if errCode := tx.DefineProperty(child, "foo", NewProperty(types.NewInt(1), child, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty child failed: %v", errCode)
	}
	if errCode := tx.DefineProperty(newParent, "FOO", NewProperty(types.NewInt(2), newParent, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty newParent failed: %v", errCode)
	}
	if errCode := store.ChangeParents(child, []types.ObjID{parent}); errCode != types.E_NONE {
		t.Fatalf("ChangeParents child failed: %v", errCode)
	}
	if errCode := tx.AdoptLiveRelationships(child, 0, parent); errCode != types.E_NONE {
		t.Fatalf("AdoptLiveRelationships failed: %v", errCode)
	}

	names, errCode := tx.DefinedPropertyNamesInAncestry(newParent)
	if errCode != types.E_NONE {
		t.Fatalf("DefinedPropertyNamesInAncestry failed: %v", errCode)
	}
	conflict, errCode := tx.HasChparentDescendantPropertyConflict(parent, names)
	if errCode != types.E_NONE {
		t.Fatalf("HasChparentDescendantPropertyConflict failed: %v", errCode)
	}
	if !conflict {
		t.Fatalf("HasChparentDescendantPropertyConflict = false, want true")
	}
}

func TestTransactionReseedInheritedPropertiesUsesStagedParents(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	left, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject left failed: %v", errCode)
	}
	right, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject right failed: %v", errCode)
	}
	child, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject child failed: %v", errCode)
	}

	tx := store.BeginSnapshot(0)
	if errCode := tx.DefineProperty(left, "foo", NewProperty(types.NewStr("left"), left, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty left failed: %v", errCode)
	}
	if errCode := tx.DefineProperty(right, "foo", NewProperty(types.NewStr("right"), right, PropRead, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty right failed: %v", errCode)
	}

	if errCode := store.ChangeParents(child, []types.ObjID{left}); errCode != types.E_NONE {
		t.Fatalf("ChangeParents left failed: %v", errCode)
	}
	if errCode := tx.AdoptLiveRelationships(child, 0, left); errCode != types.E_NONE {
		t.Fatalf("AdoptLiveRelationships left failed: %v", errCode)
	}
	if errCode := tx.ReseedInheritedProperties(child, []types.ObjID{0}); errCode != types.E_NONE {
		t.Fatalf("ReseedInheritedProperties left failed: %v", errCode)
	}
	if errCode := tx.SetPropertyValue(child, "foo", types.NewStr("override")); errCode != types.E_NONE {
		t.Fatalf("SetPropertyValue child failed: %v", errCode)
	}

	if errCode := store.ChangeParents(child, []types.ObjID{right}); errCode != types.E_NONE {
		t.Fatalf("ChangeParents right failed: %v", errCode)
	}
	if errCode := tx.AdoptLiveRelationships(child, left, right); errCode != types.E_NONE {
		t.Fatalf("AdoptLiveRelationships right failed: %v", errCode)
	}
	if errCode := tx.ReseedInheritedProperties(child, []types.ObjID{left}); errCode != types.E_NONE {
		t.Fatalf("ReseedInheritedProperties right failed: %v", errCode)
	}

	prop, errCode := tx.FindProperty(child, "foo")
	if errCode != types.E_NONE {
		t.Fatalf("FindProperty child failed: %v", errCode)
	}
	if got := prop.Value.Str(); got != "right" {
		t.Fatalf("child foo = %q, want right", got)
	}
	if prop.Owner != right || prop.Perms != PropRead {
		t.Fatalf("child foo info owner=%d perms=%v, want owner=%d perms=%v", prop.Owner, prop.Perms, right, PropRead)
	}
}

func TestTransactionDefinePropertyConflictsWithConcurrentDefinition(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}

	tx := store.BeginSnapshot(0)
	if errCode := tx.DefineProperty(0, "a", NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("tx DefineProperty failed: %v", errCode)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "a", NewProperty(types.NewInt(2), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("live DefineProperty failed: %v", errCode)
	}

	if errCode := tx.Commit(); errCode != types.E_INVARG {
		t.Fatalf("Commit = %v, want E_INVARG conflict", errCode)
	}
	if !tx.ValidationFailed() {
		t.Fatalf("transaction did not record validation failure")
	}
	value, errCode := store.DirectTxn().PropertyValue(0, "a")
	if errCode != types.E_NONE {
		t.Fatalf("PropertyValue failed: %v", errCode)
	}
	if got := value.Int(); got != 2 {
		t.Fatalf("property a = %d, want concurrent value 2", got)
	}
}

func TestTransactionDefinePropertyConflictsWithTopologyChange(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}

	tx := store.BeginSnapshot(0)
	if errCode := tx.DefineProperty(0, "a", NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("tx DefineProperty failed: %v", errCode)
	}
	if _, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false); errCode != types.E_NONE {
		t.Fatalf("CreateObject failed: %v", errCode)
	}

	if errCode := tx.Commit(); errCode != types.E_INVARG {
		t.Fatalf("Commit = %v, want E_INVARG conflict", errCode)
	}
	if !tx.ValidationFailed() {
		t.Fatalf("transaction did not record validation failure")
	}
	if _, errCode := store.DirectTxn().FindProperty(0, "a"); errCode != types.E_PROPNF {
		t.Fatalf("live FindProperty after failed commit = %v, want E_PROPNF", errCode)
	}
}

func TestTransactionDeleteDefinedPropertyStagesAndRemovesInheritedOnCommit(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "a", NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty failed: %v", errCode)
	}
	child, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject failed: %v", errCode)
	}

	tx := store.BeginSnapshot(0)
	if errCode := tx.DeleteDefinedProperty(0, "a"); errCode != types.E_NONE {
		t.Fatalf("DeleteDefinedProperty failed: %v", errCode)
	}
	if _, ok, errCode := tx.LocalProperty(0, "a"); errCode != types.E_NONE || ok {
		t.Fatalf("tx root LocalProperty ok=%v err=%v, want no local property", ok, errCode)
	}
	if _, errCode := tx.FindProperty(child, "a"); errCode != types.E_PROPNF {
		t.Fatalf("tx child FindProperty = %v, want E_PROPNF", errCode)
	}
	if _, errCode := store.DirectTxn().FindProperty(child, "a"); errCode != types.E_NONE {
		t.Fatalf("live child FindProperty before commit = %v, want inherited property", errCode)
	}

	if errCode := tx.Commit(); errCode != types.E_NONE {
		t.Fatalf("Commit failed: %v", errCode)
	}
	if _, ok, errCode := store.DirectTxn().LocalProperty(0, "a"); errCode != types.E_NONE || ok {
		t.Fatalf("live root LocalProperty ok=%v err=%v, want no local property", ok, errCode)
	}
	if _, errCode := store.DirectTxn().FindProperty(child, "a"); errCode != types.E_PROPNF {
		t.Fatalf("live child FindProperty after commit = %v, want E_PROPNF", errCode)
	}
}

func TestTransactionDeleteDefinedPropertyRemovesCommittedChildOverride(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "a", NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty failed: %v", errCode)
	}
	child, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject failed: %v", errCode)
	}
	if errCode := store.DirectTxn().SetPropertyValue(child, "a", types.NewInt(99)); errCode != types.E_NONE {
		t.Fatalf("child SetPropertyValue failed: %v", errCode)
	}

	tx := store.BeginSnapshot(0)
	if errCode := tx.DeleteDefinedProperty(0, "a"); errCode != types.E_NONE {
		t.Fatalf("DeleteDefinedProperty failed: %v", errCode)
	}
	if errCode := tx.Commit(); errCode != types.E_NONE {
		t.Fatalf("Commit failed: %v", errCode)
	}
	if _, ok, errCode := store.DirectTxn().LocalProperty(child, "a"); errCode != types.E_NONE || ok {
		t.Fatalf("live child LocalProperty ok=%v err=%v, want no local slot", ok, errCode)
	}
	if value, errCode := store.DirectTxn().PropertyValue(child, "a"); errCode != types.E_PROPNF {
		t.Fatalf("live child PropertyValue after commit = %v, %v, want E_PROPNF", value, errCode)
	}
}

func TestTransactionDeleteThenRedefinePropertyCommitsReplacement(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "a", NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty failed: %v", errCode)
	}
	child, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject failed: %v", errCode)
	}

	tx := store.BeginSnapshot(0)
	defer tx.Release()
	if errCode := tx.DeleteDefinedProperty(0, "a"); errCode != types.E_NONE {
		t.Fatalf("DeleteDefinedProperty failed: %v", errCode)
	}
	if errCode := tx.DefineProperty(0, "a", NewProperty(types.NewInt(2), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("replacement DefineProperty failed: %v", errCode)
	}
	if errCode := tx.Commit(); errCode != types.E_NONE {
		t.Fatalf("Commit failed: %v", errCode)
	}

	for _, id := range []types.ObjID{0, child} {
		value, errCode := store.DirectTxn().PropertyValue(id, "a")
		if errCode != types.E_NONE {
			t.Fatalf("PropertyValue #%d.a failed: %v", id, errCode)
		}
		if got := value.Int(); got != 2 {
			t.Fatalf("PropertyValue #%d.a = %d, want replacement 2", id, got)
		}
	}
}

func TestDeleteDefinedPropertyRemovesAnonymousChildOverride(t *testing.T) {
	for _, snapshot := range []bool{true, false} {
		store := NewStore()
		if err := store.Add(NewObject(0, 0)); err != nil {
			t.Fatalf("Add root failed: %v", err)
		}
		if errCode := store.DirectTxn().DefineProperty(0, "a", NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
			t.Fatalf("DefineProperty failed: %v", errCode)
		}
		anon, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, true)
		if errCode != types.E_NONE {
			t.Fatalf("CreateObject anonymous failed: %v", errCode)
		}
		if errCode := store.DirectTxn().SetPropertyValue(anon, "a", types.NewInt(99)); errCode != types.E_NONE {
			t.Fatalf("anonymous SetPropertyValue failed: %v", errCode)
		}

		if snapshot {
			tx := store.BeginSnapshot(0)
			if errCode := tx.DeleteDefinedProperty(0, "a"); errCode != types.E_NONE {
				t.Fatalf("DeleteDefinedProperty failed: %v", errCode)
			}
			if value, errCode := tx.PropertyValue(anon, "a"); errCode != types.E_PROPNF {
				t.Fatalf("txn anonymous PropertyValue = %v, %v, want E_PROPNF", value, errCode)
			}
			if errCode := tx.Commit(); errCode != types.E_NONE {
				t.Fatalf("Commit failed: %v", errCode)
			}
		} else if errCode := store.DirectTxn().DeleteDefinedProperty(0, "a"); errCode != types.E_NONE {
			t.Fatalf("direct DeleteDefinedProperty failed: %v", errCode)
		}

		if value, errCode := store.DirectTxn().PropertyValue(anon, "a"); errCode != types.E_PROPNF {
			t.Fatalf("snapshot=%v: anonymous PropertyValue after delete = %v, %v, want E_PROPNF", snapshot, value, errCode)
		}
	}
}

func TestDefinePropertyGivesAnonymousDescendantsOwnSlot(t *testing.T) {
	const anonOwner = types.ObjID(5)
	for _, snapshot := range []bool{true, false} {
		store := NewStore()
		if err := store.Add(NewObject(0, 0)); err != nil {
			t.Fatalf("Add root failed: %v", err)
		}
		mid, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0)
		if errCode != types.E_NONE {
			t.Fatalf("CreateObject failed: %v", errCode)
		}
		var anons []types.ObjID
		for _, parent := range []types.ObjID{0, mid} {
			anon, errCode := store.DirectTxn().CreateObject([]types.ObjID{parent}, anonOwner, true)
			if errCode != types.E_NONE {
				t.Fatalf("CreateObject anonymous failed: %v", errCode)
			}
			anons = append(anons, anon)
		}
		prop := NewProperty(types.NewInt(1), 0, PropRead|PropChown, false, true)

		checkSlots := func(tx *StoreTxn, when string) {
			t.Helper()
			for _, anon := range anons {
				view, ok, errCode := tx.LocalProperty(anon, "x")
				if errCode != types.E_NONE || !ok || view.Owner != anonOwner || !view.Clear {
					t.Fatalf("snapshot=%v %s: anonymous %v slot = %+v, %v, %v; want clear slot owned by %v", snapshot, when, anon, view, ok, errCode, anonOwner)
				}
			}
		}
		if snapshot {
			tx := store.BeginSnapshot(0)
			if errCode := tx.DefineProperty(0, "x", prop); errCode != types.E_NONE {
				t.Fatalf("DefineProperty failed: %v", errCode)
			}
			checkSlots(tx, "in txn")
			if errCode := tx.Commit(); errCode != types.E_NONE {
				t.Fatalf("Commit failed: %v", errCode)
			}
		} else if errCode := store.DirectTxn().DefineProperty(0, "x", prop); errCode != types.E_NONE {
			t.Fatalf("direct DefineProperty failed: %v", errCode)
		}
		checkSlots(store.DirectTxn(), "after")
	}
}

func TestTransactionDeleteMixedCasePropertyRemovesOrderEntry(t *testing.T) {
	for _, tc := range []struct {
		name   string
		define string
		want   []string
	}{
		{name: "redefine same name", define: "Foo", want: []string{"bar", "Foo"}},
		{name: "define other name", define: "baz", want: []string{"bar", "baz"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := NewStore()
			if err := store.Add(NewObject(0, 0)); err != nil {
				t.Fatalf("Add root failed: %v", err)
			}
			for _, name := range []string{"Foo", "bar"} {
				if errCode := store.DirectTxn().DefineProperty(0, name, NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
					t.Fatalf("DefineProperty %q failed: %v", name, errCode)
				}
			}

			tx := store.BeginSnapshot(0)
			defer tx.Release()
			if errCode := tx.DeleteDefinedProperty(0, "Foo"); errCode != types.E_NONE {
				t.Fatalf("DeleteDefinedProperty failed: %v", errCode)
			}
			if errCode := tx.DefineProperty(0, tc.define, NewProperty(types.NewInt(2), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
				t.Fatalf("DefineProperty %q failed: %v", tc.define, errCode)
			}
			names, errCode := tx.DefinedPropertyNames(0)
			if errCode != types.E_NONE {
				t.Fatalf("tx DefinedPropertyNames failed: %v", errCode)
			}
			if !slices.Equal(names, tc.want) {
				t.Fatalf("tx DefinedPropertyNames = %q, want %q", names, tc.want)
			}
			if errCode := tx.Commit(); errCode != types.E_NONE {
				t.Fatalf("Commit failed: %v", errCode)
			}
			names, errCode = store.DirectTxn().DefinedPropertyNames(0)
			if errCode != types.E_NONE {
				t.Fatalf("live DefinedPropertyNames failed: %v", errCode)
			}
			if !slices.Equal(names, tc.want) {
				t.Fatalf("live DefinedPropertyNames = %q, want %q", names, tc.want)
			}
		})
	}
}

func TestTransactionDeleteThenRedefinePropertyCommitsReplacementOnCoarsePath(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "a", NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty failed: %v", errCode)
	}

	tx := store.BeginSnapshot(0)
	defer tx.Release()
	if errCode := tx.DeleteDefinedProperty(0, "a"); errCode != types.E_NONE {
		t.Fatalf("DeleteDefinedProperty failed: %v", errCode)
	}
	if errCode := tx.DefineProperty(0, "a", NewProperty(types.NewInt(2), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("replacement DefineProperty failed: %v", errCode)
	}
	tx.MarkLiveMutated()
	if errCode := tx.Commit(); errCode != types.E_NONE {
		t.Fatalf("Commit failed: %v", errCode)
	}
	value, errCode := store.DirectTxn().PropertyValue(0, "a")
	if errCode != types.E_NONE {
		t.Fatalf("PropertyValue failed: %v", errCode)
	}
	if got := value.Int(); got != 2 {
		t.Fatalf("PropertyValue = %d, want replacement 2", got)
	}
}

func TestTransactionDeleteDefinedPropertyConflictsWithConcurrentPropertyWrite(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "a", NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty failed: %v", errCode)
	}

	tx := store.BeginSnapshot(0)
	if errCode := tx.DeleteDefinedProperty(0, "a"); errCode != types.E_NONE {
		t.Fatalf("DeleteDefinedProperty failed: %v", errCode)
	}
	if errCode := store.DirectTxn().SetPropertyValue(0, "a", types.NewInt(2)); errCode != types.E_NONE {
		t.Fatalf("SetPropertyValue failed: %v", errCode)
	}

	if errCode := tx.Commit(); errCode != types.E_INVARG {
		t.Fatalf("Commit = %v, want E_INVARG conflict", errCode)
	}
	if !tx.ValidationFailed() {
		t.Fatalf("transaction did not record validation failure")
	}
	value, errCode := store.DirectTxn().PropertyValue(0, "a")
	if errCode != types.E_NONE {
		t.Fatalf("PropertyValue failed: %v", errCode)
	}
	if got := value.Int(); got != 2 {
		t.Fatalf("property a = %d, want concurrent value 2", got)
	}
}

func TestTransactionCommitPreservesHistoricalReads(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "a", NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty failed: %v", errCode)
	}

	reader := store.BeginSnapshot(0)
	writer := store.BeginSnapshot(0)
	if errCode := writer.SetPropertyValue(0, "a", types.NewInt(2)); errCode != types.E_NONE {
		t.Fatalf("writer SetPropertyValue failed: %v", errCode)
	}
	if errCode := writer.Commit(); errCode != types.E_NONE {
		t.Fatalf("writer Commit failed: %v", errCode)
	}

	prop, errCode := reader.FindProperty(0, "a")
	if errCode != types.E_NONE {
		t.Fatalf("reader FindProperty failed: %v", errCode)
	}
	if got := prop.Value.Int(); got != 1 {
		t.Fatalf("reader property value after commit = %d, want historical value 1", got)
	}

	live, errCode := store.DirectTxn().PropertyValue(0, "a")
	if errCode != types.E_NONE {
		t.Fatalf("live PropertyValue failed: %v", errCode)
	}
	if got := live.Int(); got != 2 {
		t.Fatalf("live property value after commit = %d, want 2", got)
	}
}

func TestTransactionDisjointObjectScalarWritesBothCommit(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	childA, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject childA failed: %v", errCode)
	}
	childB, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject childB failed: %v", errCode)
	}

	txA := store.BeginSnapshot(0)
	txB := store.BeginSnapshot(0)
	if errCode := txA.SetObjectName(childA, "alpha"); errCode != types.E_NONE {
		t.Fatalf("txA SetObjectName failed: %v", errCode)
	}
	if errCode := txB.SetObjectFlag(childB, FlagRead, true); errCode != types.E_NONE {
		t.Fatalf("txB SetObjectFlag failed: %v", errCode)
	}

	if errCode := txA.Commit(); errCode != types.E_NONE {
		t.Fatalf("txA Commit failed: %v", errCode)
	}
	if errCode := txB.Commit(); errCode != types.E_NONE {
		t.Fatalf("txB Commit failed: %v", errCode)
	}

	name, errCode := store.DirectTxn().ObjectName(childA)
	if errCode != types.E_NONE {
		t.Fatalf("ObjectName childA failed: %v", errCode)
	}
	if name != "alpha" {
		t.Fatalf("childA name = %q, want alpha", name)
	}
	hasRead, errCode := store.DirectTxn().HasObjectFlag(childB, FlagRead)
	if errCode != types.E_NONE {
		t.Fatalf("HasObjectFlag childB failed: %v", errCode)
	}
	if !hasRead {
		t.Fatalf("childB read flag = false, want true")
	}
}

func TestTransactionSameObjectScalarWriteConflicts(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}

	first := store.BeginSnapshot(0)
	second := store.BeginSnapshot(0)
	if errCode := first.SetObjectName(0, "first"); errCode != types.E_NONE {
		t.Fatalf("first SetObjectName failed: %v", errCode)
	}
	if errCode := second.SetObjectFlag(0, FlagRead, true); errCode != types.E_NONE {
		t.Fatalf("second SetObjectFlag failed: %v", errCode)
	}

	if errCode := first.Commit(); errCode != types.E_NONE {
		t.Fatalf("first Commit failed: %v", errCode)
	}
	if errCode := second.Commit(); errCode != types.E_INVARG {
		t.Fatalf("second Commit = %v, want E_INVARG conflict", errCode)
	}
	if !second.ValidationFailed() {
		t.Fatalf("second transaction did not record validation failure")
	}

	name, errCode := store.DirectTxn().ObjectName(0)
	if errCode != types.E_NONE {
		t.Fatalf("ObjectName failed: %v", errCode)
	}
	if name != "first" {
		t.Fatalf("name = %q, want first", name)
	}
	hasRead, errCode := store.DirectTxn().HasObjectFlag(0, FlagRead)
	if errCode != types.E_NONE {
		t.Fatalf("HasObjectFlag failed: %v", errCode)
	}
	if hasRead {
		t.Fatalf("read flag = true, want false after conflicting write")
	}
}

func TestTransactionAdoptLiveObjectSeesCreatedObject(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}

	tx := store.BeginSnapshot(0)
	obj, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject failed: %v", errCode)
	}
	if errCode := tx.AdoptLiveObject(obj); errCode != types.E_NONE {
		t.Fatalf("AdoptLiveObject failed: %v", errCode)
	}
	if errCode := tx.SetObjectOwner(obj, obj); errCode != types.E_NONE {
		t.Fatalf("SetObjectOwner on adopted object failed: %v", errCode)
	}
	if errCode := tx.Commit(); errCode != types.E_NONE {
		t.Fatalf("Commit failed: %v", errCode)
	}
	owner, errCode := store.DirectTxn().ObjectOwner(obj)
	if errCode != types.E_NONE {
		t.Fatalf("ObjectOwner failed: %v", errCode)
	}
	if owner != obj {
		t.Fatalf("owner = #%d, want #%d", owner, obj)
	}
}

func TestTransactionObjectLocationStagesUntilCommit(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	obj, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject failed: %v", errCode)
	}

	tx := store.BeginSnapshot(0)
	if errCode := tx.SetObjectLocationRaw(obj, 0); errCode != types.E_NONE {
		t.Fatalf("SetObjectLocationRaw failed: %v", errCode)
	}
	txLocation, errCode := tx.Location(obj)
	if errCode != types.E_NONE {
		t.Fatalf("tx Location failed: %v", errCode)
	}
	if txLocation != 0 {
		t.Fatalf("tx location = %d, want 0", txLocation)
	}
	liveLocation, errCode := store.DirectTxn().Location(obj)
	if errCode != types.E_NONE {
		t.Fatalf("live Location failed: %v", errCode)
	}
	if liveLocation != types.ObjNothing {
		t.Fatalf("live location before commit = %d, want #-1", liveLocation)
	}

	if errCode := tx.Commit(); errCode != types.E_NONE {
		t.Fatalf("Commit failed: %v", errCode)
	}
	liveLocation, errCode = store.DirectTxn().Location(obj)
	if errCode != types.E_NONE {
		t.Fatalf("live Location after commit failed: %v", errCode)
	}
	if liveLocation != 0 {
		t.Fatalf("live location after commit = %d, want 0", liveLocation)
	}
}

func TestTransactionObjectLocationConflicts(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	obj, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject obj failed: %v", errCode)
	}
	other, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject other failed: %v", errCode)
	}

	tx := store.BeginSnapshot(0)
	if errCode := tx.SetObjectLocationRaw(obj, 0); errCode != types.E_NONE {
		t.Fatalf("tx SetObjectLocationRaw failed: %v", errCode)
	}
	if errCode := store.DirectTxn().SetObjectLocationRaw(obj, other); errCode != types.E_NONE {
		t.Fatalf("live SetObjectLocationRaw failed: %v", errCode)
	}

	if errCode := tx.Commit(); errCode != types.E_INVARG {
		t.Fatalf("Commit = %v, want E_INVARG conflict", errCode)
	}
	if !tx.ValidationFailed() {
		t.Fatalf("transaction did not record validation failure")
	}
	liveLocation, errCode := store.DirectTxn().Location(obj)
	if errCode != types.E_NONE {
		t.Fatalf("live Location failed: %v", errCode)
	}
	if liveLocation != other {
		t.Fatalf("live location = %d, want concurrent location %d", liveLocation, other)
	}
}

func TestTransactionScalarAndPropertyWritesSameObjectBothCommit(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "a", NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty failed: %v", errCode)
	}

	scalarTx := store.BeginSnapshot(0)
	propertyTx := store.BeginSnapshot(0)
	if errCode := scalarTx.SetObjectName(0, "renamed"); errCode != types.E_NONE {
		t.Fatalf("scalarTx SetObjectName failed: %v", errCode)
	}
	if errCode := propertyTx.SetPropertyValue(0, "a", types.NewInt(2)); errCode != types.E_NONE {
		t.Fatalf("propertyTx SetPropertyValue failed: %v", errCode)
	}

	if errCode := scalarTx.Commit(); errCode != types.E_NONE {
		t.Fatalf("scalarTx Commit failed: %v", errCode)
	}
	if errCode := propertyTx.Commit(); errCode != types.E_NONE {
		t.Fatalf("propertyTx Commit failed: %v", errCode)
	}
	if propertyTx.ValidationFailed() {
		t.Fatalf("successful property transaction recorded validation failure")
	}

	name, errCode := store.DirectTxn().ObjectName(0)
	if errCode != types.E_NONE {
		t.Fatalf("ObjectName failed: %v", errCode)
	}
	if name != "renamed" {
		t.Fatalf("name = %q, want renamed", name)
	}
	value, errCode := store.DirectTxn().PropertyValue(0, "a")
	if errCode != types.E_NONE {
		t.Fatalf("PropertyValue failed: %v", errCode)
	}
	if got := value.Int(); got != 2 {
		t.Fatalf("property a = %d, want 2", got)
	}
}

func TestTransactionFindVerbTracksReadAndScan(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	if _, errCode := store.AddVerb(0, NewVerb([]string{"look"}, 0, VerbRead|VerbExecute, VerbArgs{This: "none", Prep: "none", That: "none"}, []string{"return 1;"})); errCode != types.E_NONE {
		t.Fatalf("AddVerb failed: %v", errCode)
	}

	tx := store.BeginSnapshot(0)
	if _, _, err := tx.FindVerb(0, "look"); err != nil {
		t.Fatalf("FindVerb failed: %v", err)
	}

	live := store.load(0)
	verb := live.verbList[0]
	if got, ok := tx.verbReads.get(verbKey{objID: 0, id: verb.id}); !ok || got != verb.version {
		t.Fatalf("verb read version = %d, want %d", got, verb.version)
	}
	if got := tx.verbScans.value(0); got != live.verbVersion {
		t.Fatalf("verb scan version = %d, want %d", got, live.verbVersion)
	}
}

func TestTransactionVerbByIndexTracksReadAndScan(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	if _, errCode := store.AddVerb(0, NewVerb([]string{"look"}, 0, VerbRead|VerbExecute, VerbArgs{This: "none", Prep: "none", That: "none"}, nil)); errCode != types.E_NONE {
		t.Fatalf("AddVerb failed: %v", errCode)
	}

	tx := store.BeginSnapshot(0)
	if _, errCode := tx.VerbByIndex(0, 0); errCode != types.E_NONE {
		t.Fatalf("VerbByIndex failed: %v", errCode)
	}

	live := store.load(0)
	verb := live.verbList[0]
	if got, ok := tx.verbReads.get(verbKey{objID: 0, id: verb.id}); !ok || got != verb.version {
		t.Fatalf("verb read version = %d, want %d", got, verb.version)
	}
	if got := tx.verbScans.value(0); got != live.verbVersion {
		t.Fatalf("verb scan version = %d, want %d", got, live.verbVersion)
	}
}

func TestTransactionVerbReadInvalidatesCommit(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "a", NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty failed: %v", errCode)
	}
	if _, errCode := store.AddVerb(0, NewVerb([]string{"look"}, 0, VerbRead|VerbExecute, VerbArgs{This: "none", Prep: "none", That: "none"}, []string{"return 1;"})); errCode != types.E_NONE {
		t.Fatalf("AddVerb failed: %v", errCode)
	}

	tx := store.BeginSnapshot(0)
	if _, _, err := tx.FindVerb(0, "look"); err != nil {
		t.Fatalf("FindVerb failed: %v", err)
	}
	if errCode := store.DirectTxn().SetVerbCode(0, "look", []string{"return 2;"}); errCode != types.E_NONE {
		t.Fatalf("SetVerbCode failed: %v", errCode)
	}
	if errCode := tx.SetPropertyValue(0, "a", types.NewInt(2)); errCode != types.E_NONE {
		t.Fatalf("tx SetPropertyValue failed: %v", errCode)
	}

	if errCode := tx.Commit(); errCode != types.E_INVARG {
		t.Fatalf("tx Commit = %v, want E_INVARG conflict", errCode)
	}
	if !tx.ValidationFailed() {
		t.Fatalf("transaction did not record validation failure")
	}
	value, errCode := store.DirectTxn().PropertyValue(0, "a")
	if errCode != types.E_NONE {
		t.Fatalf("PropertyValue failed: %v", errCode)
	}
	if got := value.Int(); got != 1 {
		t.Fatalf("property a = %d, want unchanged value 1", got)
	}
}

func TestTransactionSetVerbCodeStagesUntilCommit(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	if _, errCode := store.AddVerb(0, NewVerb([]string{"look"}, 0, VerbRead|VerbExecute, VerbArgs{This: "none", Prep: "none", That: "none"}, []string{"return 1;"})); errCode != types.E_NONE {
		t.Fatalf("AddVerb failed: %v", errCode)
	}

	tx := store.BeginSnapshot(0)
	if errCode := tx.SetVerbCode(0, "look", []string{"return 2;"}); errCode != types.E_NONE {
		t.Fatalf("tx SetVerbCode failed: %v", errCode)
	}

	txVerb, _, err := tx.FindVerb(0, "look")
	if err != nil {
		t.Fatalf("tx FindVerb failed: %v", err)
	}
	if len(txVerb.Code) != 1 || txVerb.Code[0] != "return 2;" {
		t.Fatalf("tx verb code = %#v, want staged code", txVerb.Code)
	}
	liveVerb, _, err := store.DirectTxn().FindVerb(0, "look")
	if err != nil {
		t.Fatalf("live FindVerb failed: %v", err)
	}
	if len(liveVerb.Code) != 1 || liveVerb.Code[0] != "return 1;" {
		t.Fatalf("live verb code before commit = %#v, want original code", liveVerb.Code)
	}

	if errCode := tx.Commit(); errCode != types.E_NONE {
		t.Fatalf("tx Commit failed: %v", errCode)
	}
	liveVerb, _, err = store.DirectTxn().FindVerb(0, "look")
	if err != nil {
		t.Fatalf("live FindVerb after commit failed: %v", err)
	}
	if len(liveVerb.Code) != 1 || liveVerb.Code[0] != "return 2;" {
		t.Fatalf("live verb code after commit = %#v, want staged code", liveVerb.Code)
	}
}

// set_verb_code by name resolves only verbs defined on the named object (Toast
// verbs.cc:229-236 find_described_verb -> db_find_defined_verb). A verb the
// object only inherits is E_VERBNF, and the ancestor keeps its code.
func TestTransactionSetVerbCodeInheritedVerbIsVerbNotFound(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	if _, errCode := store.AddVerb(0, NewVerb([]string{"look"}, 0, VerbRead|VerbExecute, VerbArgs{This: "this", Prep: "none", That: "this"}, []string{"return 1;"})); errCode != types.E_NONE {
		t.Fatalf("AddVerb failed: %v", errCode)
	}
	childID, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject child failed: %v", errCode)
	}

	tx := store.BeginSnapshot(0)
	if errCode := tx.SetVerbCode(childID, "look", []string{"return 9;"}); errCode != types.E_VERBNF {
		t.Fatalf("tx SetVerbCode on inherited verb = %v, want E_VERBNF", errCode)
	}
	if errCode := tx.Commit(); errCode != types.E_NONE {
		t.Fatalf("tx Commit failed: %v", errCode)
	}
	parentVerb, err := store.DirectTxn().FindVerbOnObject(0, "look")
	if err != nil {
		t.Fatalf("parent FindVerbOnObject failed: %v", err)
	}
	if len(parentVerb.Code) != 1 || parentVerb.Code[0] != "return 1;" {
		t.Fatalf("parent verb code = %#v, want original code", parentVerb.Code)
	}
}

func TestTransactionAdoptLiveVerbsSeesAddedVerb(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}

	tx := store.BeginSnapshot(0)
	names, errCode := tx.VerbNames(0)
	if errCode != types.E_NONE {
		t.Fatalf("tx VerbNames failed: %v", errCode)
	}
	if len(names) != 0 {
		t.Fatalf("tx VerbNames before add = %#v, want none", names)
	}
	verb := NewVerb([]string{"look"}, 0, VerbRead|VerbExecute, VerbArgs{This: "none", Prep: "none", That: "none"}, nil)
	if _, errCode := store.AddVerb(0, verb); errCode != types.E_NONE {
		t.Fatalf("AddVerb failed: %v", errCode)
	}
	if errCode := tx.AdoptLiveVerbs(0); errCode != types.E_NONE {
		t.Fatalf("AdoptLiveVerbs failed: %v", errCode)
	}
	if errCode := tx.SetVerbCode(0, "look", []string{"return 2;"}); errCode != types.E_NONE {
		t.Fatalf("tx SetVerbCode failed: %v", errCode)
	}
	if errCode := tx.Commit(); errCode != types.E_NONE {
		t.Fatalf("Commit failed: %v", errCode)
	}
	verbView, _, err := store.DirectTxn().FindVerb(0, "look")
	if err != nil {
		t.Fatalf("FindVerb failed: %v", err)
	}
	if len(verbView.Code) != 1 || verbView.Code[0] != "return 2;" {
		t.Fatalf("verb code = %#v, want return 2", verbView.Code)
	}
}

func TestTransactionCallableLookupDoesNotExposeWaifOnlyVerbToObjectCall(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}

	tx := store.BeginSnapshot(0)
	defer tx.Release()
	if _, errCode := store.AddVerb(0, NewVerb([]string{":foo"}, 0, VerbRead|VerbExecute, VerbArgs{This: "this", Prep: "none", That: "this"}, []string{"return 99;"})); errCode != types.E_NONE {
		t.Fatalf("AddVerb failed: %v", errCode)
	}
	if errCode := tx.AdoptLiveVerbs(0); errCode != types.E_NONE {
		t.Fatalf("AdoptLiveVerbs failed: %v", errCode)
	}

	if _, _, err := tx.FindCallableVerb(0, "foo"); err == nil {
		t.Fatal("object call resolved waif-only :foo verb, want verb not found")
	}
	if _, _, err := tx.FindCallableVerb(0, ":foo"); err != nil {
		t.Fatalf("waif call did not resolve :foo verb: %v", err)
	}
}

func TestTransactionAdoptLiveVerbsPreservesStagedCode(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}

	tx := store.BeginSnapshot(0)
	if _, errCode := store.AddVerb(0, NewVerb([]string{"first"}, 0, VerbRead|VerbExecute, VerbArgs{This: "none", Prep: "none", That: "none"}, nil)); errCode != types.E_NONE {
		t.Fatalf("AddVerb first failed: %v", errCode)
	}
	if errCode := tx.AdoptLiveVerbs(0); errCode != types.E_NONE {
		t.Fatalf("AdoptLiveVerbs first failed: %v", errCode)
	}
	if errCode := tx.SetVerbCode(0, "first", []string{"return 1;"}); errCode != types.E_NONE {
		t.Fatalf("tx SetVerbCode first failed: %v", errCode)
	}
	if _, errCode := store.AddVerb(0, NewVerb([]string{"second"}, 0, VerbRead|VerbExecute, VerbArgs{This: "none", Prep: "none", That: "none"}, nil)); errCode != types.E_NONE {
		t.Fatalf("AddVerb second failed: %v", errCode)
	}
	if errCode := tx.AdoptLiveVerbs(0); errCode != types.E_NONE {
		t.Fatalf("AdoptLiveVerbs second failed: %v", errCode)
	}

	verbView, _, err := tx.FindVerb(0, "first")
	if err != nil {
		t.Fatalf("FindVerb first failed: %v", err)
	}
	if len(verbView.Code) != 1 || verbView.Code[0] != "return 1;" {
		t.Fatalf("first staged code = %#v, want return 1", verbView.Code)
	}
}

func TestTransactionLiveMutationDoesNotRebaseUnrelatedReads(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	other, errCode := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject failed: %v", errCode)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "read", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty read failed: %v", errCode)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "write", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty write failed: %v", errCode)
	}

	tx := store.BeginSnapshot(0)
	defer tx.Release()
	if _, errCode := tx.PropertyValue(0, "read"); errCode != types.E_NONE {
		t.Fatalf("PropertyValue read failed: %v", errCode)
	}

	if _, errCode := store.AddVerb(other, NewVerb([]string{"live"}, 0, VerbRead|VerbExecute, VerbArgs{}, nil)); errCode != types.E_NONE {
		t.Fatalf("AddVerb failed: %v", errCode)
	}
	tx.MarkLiveMutated()
	if errCode := tx.AdoptLiveVerbs(other); errCode != types.E_NONE {
		t.Fatalf("AdoptLiveVerbs failed: %v", errCode)
	}

	concurrent := store.BeginSnapshot(0)
	if errCode := concurrent.SetPropertyValue(0, "read", types.NewInt(1)); errCode != types.E_NONE {
		t.Fatalf("concurrent SetPropertyValue failed: %v", errCode)
	}
	if errCode := concurrent.Commit(); errCode != types.E_NONE {
		t.Fatalf("concurrent Commit failed: %v", errCode)
	}
	concurrent.Release()

	if errCode := tx.SetPropertyValue(0, "write", types.NewInt(1)); errCode != types.E_NONE {
		t.Fatalf("SetPropertyValue write failed: %v", errCode)
	}
	if errCode := tx.Commit(); errCode != types.E_INVARG {
		t.Fatalf("Commit = %v, want E_INVARG conflict", errCode)
	}
	if !tx.ValidationFailed() {
		t.Fatal("transaction did not record validation failure")
	}
	value, errCode := store.DirectTxn().PropertyValue(0, "write")
	if errCode != types.E_NONE {
		t.Fatalf("live PropertyValue write failed: %v", errCode)
	}
	if got := value.Int(); got != 0 {
		t.Fatalf("write property = %d, want unchanged 0", got)
	}
}

func TestTransactionForgetObjectDropsStagedVerbCode(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}

	tx := store.BeginSnapshot(0)
	if _, errCode := store.AddVerb(0, NewVerb([]string{"scratch"}, 0, VerbRead|VerbExecute, VerbArgs{This: "none", Prep: "none", That: "none"}, nil)); errCode != types.E_NONE {
		t.Fatalf("AddVerb failed: %v", errCode)
	}
	if errCode := tx.AdoptLiveVerbs(0); errCode != types.E_NONE {
		t.Fatalf("AdoptLiveVerbs failed: %v", errCode)
	}
	if errCode := tx.SetVerbCode(0, "scratch", []string{"return 1;"}); errCode != types.E_NONE {
		t.Fatalf("tx SetVerbCode failed: %v", errCode)
	}
	if err := store.Recycle(0); err != nil {
		t.Fatalf("Recycle failed: %v", err)
	}
	tx.ForgetObject(0)
	if errCode := tx.Commit(); errCode != types.E_NONE {
		t.Fatalf("Commit after ForgetObject failed: %v", errCode)
	}
}

func TestTransactionSetVerbCodeByIndexStagesUntilCommit(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	if _, errCode := store.AddVerb(0, NewVerb([]string{"look"}, 0, VerbRead|VerbExecute, VerbArgs{This: "none", Prep: "none", That: "none"}, []string{"return 1;"})); errCode != types.E_NONE {
		t.Fatalf("AddVerb failed: %v", errCode)
	}

	tx := store.BeginSnapshot(0)
	if errCode := tx.SetVerbCodeByIndex(0, 0, []string{"return 2;"}); errCode != types.E_NONE {
		t.Fatalf("tx SetVerbCodeByIndex failed: %v", errCode)
	}

	txVerb, errCode := tx.VerbByIndex(0, 0)
	if errCode != types.E_NONE {
		t.Fatalf("tx VerbByIndex failed: %v", errCode)
	}
	if len(txVerb.Code) != 1 || txVerb.Code[0] != "return 2;" {
		t.Fatalf("tx verb code = %#v, want staged code", txVerb.Code)
	}
	liveVerb, errCode := store.DirectTxn().VerbByIndex(0, 0)
	if errCode != types.E_NONE {
		t.Fatalf("live VerbByIndex failed: %v", errCode)
	}
	if len(liveVerb.Code) != 1 || liveVerb.Code[0] != "return 1;" {
		t.Fatalf("live verb code before commit = %#v, want original code", liveVerb.Code)
	}

	if errCode := tx.Commit(); errCode != types.E_NONE {
		t.Fatalf("tx Commit failed: %v", errCode)
	}
	liveVerb, errCode = store.DirectTxn().VerbByIndex(0, 0)
	if errCode != types.E_NONE {
		t.Fatalf("live VerbByIndex after commit failed: %v", errCode)
	}
	if len(liveVerb.Code) != 1 || liveVerb.Code[0] != "return 2;" {
		t.Fatalf("live verb code after commit = %#v, want staged code", liveVerb.Code)
	}
}

func TestTransactionSetVerbCodeConflicts(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	if _, errCode := store.AddVerb(0, NewVerb([]string{"look"}, 0, VerbRead|VerbExecute, VerbArgs{This: "none", Prep: "none", That: "none"}, []string{"return 1;"})); errCode != types.E_NONE {
		t.Fatalf("AddVerb failed: %v", errCode)
	}

	tx := store.BeginSnapshot(0)
	if errCode := tx.SetVerbCode(0, "look", []string{"return 2;"}); errCode != types.E_NONE {
		t.Fatalf("tx SetVerbCode failed: %v", errCode)
	}
	if errCode := store.DirectTxn().SetVerbCode(0, "look", []string{"return 3;"}); errCode != types.E_NONE {
		t.Fatalf("live SetVerbCode failed: %v", errCode)
	}

	if errCode := tx.Commit(); errCode != types.E_INVARG {
		t.Fatalf("tx Commit = %v, want E_INVARG conflict", errCode)
	}
	if !tx.ValidationFailed() {
		t.Fatalf("transaction did not record validation failure")
	}
	liveVerb, _, err := store.DirectTxn().FindVerb(0, "look")
	if err != nil {
		t.Fatalf("live FindVerb failed: %v", err)
	}
	if len(liveVerb.Code) != 1 || liveVerb.Code[0] != "return 3;" {
		t.Fatalf("live verb code after conflict = %#v, want concurrent code", liveVerb.Code)
	}
}

func TestTransactionVisitPropertyValuesSeesStagedWrites(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	if errCode := store.DirectTxn().DefineProperty(0, "a", NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty failed: %v", errCode)
	}

	tx := store.BeginSnapshot(0)
	if errCode := tx.SetPropertyValue(0, "a", types.NewInt(2)); errCode != types.E_NONE {
		t.Fatalf("SetPropertyValue failed: %v", errCode)
	}
	var values []types.Value
	errCode := tx.VisitPropertyValues(0, func(value types.Value) {
		values = append(values, value)
	})
	if errCode != types.E_NONE {
		t.Fatalf("VisitPropertyValues failed: %v", errCode)
	}
	if len(values) != 1 {
		t.Fatalf("visited %d values, want 1", len(values))
	}
	if got := values[0].Int(); got != 2 {
		t.Fatalf("visited value = %d, want 2", got)
	}
}

func TestStoreTxnCommitAndRenewConflictLeavesTransactionIntact(t *testing.T) {
	store := NewStore()
	root := NewObjectBuilder(0)
	root.SetOwner(0)
	root.SetProperty("value", NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true))
	if err := store.Add(root.Build()); err != nil {
		t.Fatalf("add root: %v", err)
	}

	first := store.BeginSnapshot(0)
	t.Cleanup(first.Release)
	if errCode := first.SetPropertyValue(0, "value", types.NewInt(2)); errCode != types.E_NONE {
		t.Fatalf("stage first value: %v", errCode)
	}
	second := store.BeginSnapshot(0)
	if errCode := second.SetPropertyValue(0, "value", types.NewInt(3)); errCode != types.E_NONE {
		second.Release()
		t.Fatalf("stage concurrent value: %v", errCode)
	}
	if errCode := second.Commit(); errCode != types.E_NONE {
		second.Release()
		t.Fatalf("commit concurrent value: %v", errCode)
	}
	second.Release()

	next, published, errCode := first.CommitAndRenew()
	if errCode != types.E_INVARG {
		t.Fatalf("CommitAndRenew conflict = %v, want E_INVARG", errCode)
	}
	if next != first {
		t.Fatal("CommitAndRenew conflict replaced the original transaction")
	}
	if published {
		t.Fatal("CommitAndRenew conflict reported writes published")
	}
	if !first.HasWrites() {
		t.Fatal("CommitAndRenew conflict discarded staged writes")
	}
	if first.released.Load() {
		t.Fatal("CommitAndRenew conflict released the original transaction")
	}
	value, errCode := store.DirectTxn().PropertyValue(0, "value")
	if errCode != types.E_NONE || value.Type() != types.TYPE_INT || value.Int() != 3 {
		t.Fatalf("live value after conflict = %v (%v), want concurrent value 3", value, errCode)
	}
}

func TestStoreTxnCommitAndRenewPublishesAndPreservesGateExemption(t *testing.T) {
	store := NewStore()
	root := NewObjectBuilder(0)
	root.SetOwner(0)
	root.SetProperty("value", NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true))
	if err := store.Add(root.Build()); err != nil {
		t.Fatalf("add root: %v", err)
	}

	grant, _ := store.AcquireExclusive(context.Background())
	t.Cleanup(func() { grant.Release() })
	tx := store.BeginSnapshot(0)
	tx.BindExclusiveGrant(grant)
	if errCode := tx.SetPropertyValue(0, "value", types.NewInt(2)); errCode != types.E_NONE {
		tx.Release()
		t.Fatalf("stage value: %v", errCode)
	}

	next, published, errCode := tx.CommitAndRenew()
	if errCode != types.E_NONE {
		tx.Release()
		t.Fatalf("CommitAndRenew: %v", errCode)
	}
	t.Cleanup(next.Release)
	if !published {
		t.Fatal("CommitAndRenew did not report staged writes published")
	}
	if next == tx {
		t.Fatal("CommitAndRenew returned the original transaction")
	}
	if !tx.released.Load() {
		t.Fatal("CommitAndRenew did not release the original transaction")
	}
	if !next.gateExempt {
		t.Fatal("CommitAndRenew replacement lost escalation-gate exemption")
	}
	if next.ReadTimestamp() != store.DirectTxn().ReadTimestamp() {
		t.Fatalf("replacement timestamp = %d, want current store timestamp %d", next.ReadTimestamp(), store.DirectTxn().ReadTimestamp())
	}
	value, errCode := next.PropertyValue(0, "value")
	if errCode != types.E_NONE || value.Type() != types.TYPE_INT || value.Int() != 2 {
		t.Fatalf("replacement value = %v (%v), want published value 2", value, errCode)
	}
}

// TestTransactionAdoptAndCommitAnonymousObject is the regression guard for the F2
// merge gap: a runtime-created anonymous object lives out-of-band in s.anonObjects
// (no numbered slot). The MVCC read-transaction resolvers were only
// numbered-aware, so create($object, 1) (-> tx.AdoptLiveObject on the anon id) and
// any commit whose write footprint targets the anon returned E_INVIND, cascading to
// 95 conformance failures. This test exercises both the adoption resolver and the
// commit apply path.
func TestTransactionAdoptAndCommitAnonymousObject(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add #0: %v", err)
	}
	// Inheritable property the anon will write through its parent #0.
	if errCode := store.DirectTxn().DefineProperty(0, "a", NewProperty(types.NewInt(1), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty #0.a: %v", errCode)
	}

	// Runtime-created anonymous object: lands in s.anonObjects, not the numbered map.
	anon, ec := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, true /*anonymous*/)
	if ec != types.E_NONE {
		t.Fatalf("CreateObject anonymous: %v", ec)
	}

	tx := store.BeginSnapshot(0)

	// (1) PRIMARY: adoption of a freshly-created anon must succeed (was E_INVIND).
	if errCode := tx.AdoptLiveObject(anon); errCode != types.E_NONE {
		t.Fatalf("AdoptLiveObject(anon) = %v, want E_NONE", errCode)
	}

	// (2) The anon round-trips valid + anonymous through the txn.
	if !tx.Valid(anon) {
		t.Fatalf("tx.Valid(anon) = false, want true")
	}
	isAnon, errCode := tx.ObjectIsAnonymous(anon)
	if errCode != types.E_NONE {
		t.Fatalf("tx.ObjectIsAnonymous(anon) err = %v", errCode)
	}
	if !isAnon {
		t.Fatalf("tx.ObjectIsAnonymous(anon) = false, want true")
	}

	// (3) SIBLING COVERAGE: stage a property-value write on the anon, then commit.
	// The shared-lock route previously returned E_INVIND for an anonymous id.
	if errCode := tx.SetPropertyValue(anon, "a", types.NewInt(2)); errCode != types.E_NONE {
		t.Fatalf("SetPropertyValue(anon, a) = %v, want E_NONE", errCode)
	}
	if errCode := tx.Commit(); errCode != types.E_NONE {
		t.Fatalf("Commit() = %v, want E_NONE", errCode)
	}

	// (4) The committed value is readable from a fresh read transaction.
	tx2 := store.BeginSnapshot(0)
	value, errCode := tx2.PropertyValue(anon, "a")
	if errCode != types.E_NONE {
		t.Fatalf("PropertyValue(anon, a) after commit = %v, want E_NONE", errCode)
	}
	if got := value.Int(); got != 2 {
		t.Fatalf("PropertyValue(anon, a) after commit = %d, want 2", got)
	}
}
