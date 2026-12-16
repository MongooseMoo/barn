package store

import (
	"github.com/MongooseMoo/barn/types"
	"slices"
	"testing"
)

func TestStoreBasics(t *testing.T) {
	store := NewStore()

	// Test initial state
	if store.DirectTxn().MaxObject() != -1 {
		t.Errorf("MaxObject() = %d, want -1", store.DirectTxn().MaxObject())
	}

	if store.NextID() != 0 {
		t.Errorf("NextID() = %d, want 0", store.NextID())
	}

	// Add an object
	obj := NewObject(0, 0)
	if err := store.Add(obj); err != nil {
		t.Fatalf("Add() failed: %v", err)
	}

	// Check max object updated
	if store.DirectTxn().MaxObject() != 0 {
		t.Errorf("MaxObject() = %d, want 0", store.DirectTxn().MaxObject())
	}

	if store.NextID() != 1 {
		t.Errorf("NextID() = %d, want 1", store.NextID())
	}

	// Get object
	retrieved, ok := store.Get(0)
	if !ok {
		t.Fatal("Get(0) returned nil")
	}
	if retrieved.ID != 0 {
		t.Errorf("Retrieved object ID = %d, want 0", retrieved.ID)
	}
}

func TestStoreValid(t *testing.T) {
	store := NewStore()

	// Negative IDs are sentinels
	if store.DirectTxn().Valid(-1) {
		t.Error("Valid(-1) = true, want false (sentinel)")
	}

	if store.DirectTxn().Valid(-2) {
		t.Error("Valid(-2) = true, want false (sentinel)")
	}

	// Non-existent object
	if store.DirectTxn().Valid(99) {
		t.Error("Valid(99) = true, want false (doesn't exist)")
	}

	// Add object
	obj := NewObject(0, 0)
	store.Add(obj)

	if !store.DirectTxn().Valid(0) {
		t.Error("Valid(0) = false, want true (exists)")
	}

	// Recycle object
	store.Recycle(0)

	if store.DirectTxn().Valid(0) {
		t.Error("Valid(0) = true, want false (recycled)")
	}
}

func TestStoreRecycle(t *testing.T) {
	store := NewStore()

	obj := NewObject(0, 0)
	store.Add(obj)

	// Recycle
	if err := store.Recycle(0); err != nil {
		t.Fatalf("Recycle() failed: %v", err)
	}

	// Check recycled
	if _, ok := store.Get(0); ok {
		t.Error("Get(0) returned object after recycle, want nil")
	}

	// Check flags set
	unsafe, ok := store.GetUnsafe(0)
	if !ok {
		t.Fatal("GetUnsafe(0) returned no object after recycle")
	}
	if !unsafe.Flags.Has(FlagRecycled) {
		t.Error("FlagRecycled not set")
	}
	if !unsafe.Flags.Has(FlagInvalid) {
		t.Error("FlagInvalid not set")
	}

	// Can't recycle twice
	if err := store.Recycle(0); err == nil {
		t.Error("Recycle() succeeded on already recycled object, want error")
	}
}

func TestStoreMaxObjectAfterRecycle(t *testing.T) {
	store := NewStore()

	// Create objects #0, #1, #2
	store.Add(NewObject(0, 0))
	store.Add(NewObject(1, 0))
	store.Add(NewObject(2, 0))

	if store.DirectTxn().MaxObject() != 2 {
		t.Errorf("MaxObject() = %d, want 2", store.DirectTxn().MaxObject())
	}

	// Recycle #1
	store.Recycle(1)

	// MaxObject should still be 2 (high-water mark)
	if store.DirectTxn().MaxObject() != 2 {
		t.Errorf("MaxObject() = %d, want 2 (high-water mark)", store.DirectTxn().MaxObject())
	}

	// NextID should be 3 (sequential allocation)
	if store.NextID() != 3 {
		t.Errorf("NextID() = %d, want 3", store.NextID())
	}
}

func TestRecreateWithInvalidParentLeavesStoreUnchanged(t *testing.T) {
	s := NewStore()
	for _, id := range []types.ObjID{0, 1, 2} {
		if err := s.Add(NewObject(id, 0)); err != nil {
			t.Fatalf("Add #%d: %v", id, err)
		}
	}
	for _, id := range []types.ObjID{1, 2} {
		if err := s.Recycle(id); err != nil {
			t.Fatalf("Recycle #%d: %v", id, err)
		}
	}
	old := s.load(1)
	clock := s.clock.Load()
	dispatchShape := s.dispatch.shapeChangeTS.Load()
	propertyShape := s.props.shapeChangeTS.Load()
	history := s.historyHead(1).entries()
	for _, parent := range []types.ObjID{2, 999} {
		if err := s.Recreate(1, parent, 0); err == nil {
			t.Errorf("Recreate with parent #%d succeeded", parent)
		}
		if got := s.clock.Load(); got != clock {
			t.Errorf("parent #%d changed the store clock from %d to %d", parent, clock, got)
		}
		if got := s.historyHead(1).entries(); !slices.Equal(got, history) {
			t.Errorf("parent #%d changed the recycled slot history from %v to %v", parent, history, got)
		}
		if s.load(1) != old || s.dispatch.shapeChangeTS.Load() != dispatchShape || s.props.shapeChangeTS.Load() != propertyShape {
			t.Errorf("parent #%d changed the recycled slot or a resolution shape clock", parent)
		}
	}
}

func TestRecreateWithNothingParentReusesRecycledSlot(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, -1)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	obj, errCode := store.DirectTxn().CreateObject([]types.ObjID{types.ObjNothing}, 0, false)
	if errCode != types.E_NONE {
		t.Fatalf("CreateObject failed: %v", errCode)
	}
	if err := store.Recycle(obj); err != nil {
		t.Fatalf("Recycle failed: %v", err)
	}
	if err := store.Recreate(obj, types.ObjNothing, 0); err != nil {
		t.Fatalf("Recreate failed: %v", err)
	}
	if !store.DirectTxn().Valid(obj) {
		t.Fatalf("recreated object is not valid")
	}
	if parent, errCode := store.DirectTxn().Parent(obj); errCode != types.E_NONE || parent != types.ObjNothing {
		t.Fatalf("Parent = %d, %v; want #-1, E_NONE", parent, errCode)
	}
	if next := store.LowestFreeID(); next == obj {
		t.Fatalf("LowestFreeID still returns recreated object %d", obj)
	}
}

// A slot loaded from a database as "#N recycled" has no placeholder object,
// only a raised max_object(); recreate() must still reuse it, as Toast accepts
// any invalid id in 1..db_last_used_objid() (objects.cc bf_recreate).
func TestRecreateReusesLoadedRecycledSlot(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, -1)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	if err := store.Add(NewObject(2, -1)); err != nil {
		t.Fatalf("Add #2 failed: %v", err)
	}
	store.AddRecycledSlot(1)
	if err := store.Recreate(1, 2, 0); err != nil {
		t.Fatalf("Recreate of loaded recycled slot failed: %v", err)
	}
	if !store.DirectTxn().Valid(1) {
		t.Fatalf("recreated object is not valid")
	}
	if parent, errCode := store.DirectTxn().Parent(1); errCode != types.E_NONE || parent != 2 {
		t.Fatalf("Parent = %d, %v; want #2, E_NONE", parent, errCode)
	}
	// Still refused: a valid object, #0, and an id past max_object().
	for _, id := range []types.ObjID{1, 0, 3} {
		if err := store.Recreate(id, types.ObjNothing, 0); err == nil {
			t.Errorf("Recreate(#%d) succeeded; want an error", id)
		}
	}
}

// Anonymous objects take no object number in ToastStunt (db_renumber_object scans
// only objects[], db_objects.cc:550-552), so LowestFreeID must never offer the id
// of a live or recycled anonymous object to renumber().
func TestLowestFreeIDSkipsAnonymousObjectIDs(t *testing.T) {
	for _, recycleAnon := range []bool{false, true} {
		store := NewStore()
		if err := store.Add(NewObject(0, -1)); err != nil {
			t.Fatalf("Add root failed: %v", err)
		}
		anon, errCode := store.DirectTxn().CreateObject([]types.ObjID{types.ObjNothing}, 0, true)
		if errCode != types.E_NONE {
			t.Fatalf("CreateObject(anonymous) failed: %v", errCode)
		}
		if recycleAnon {
			if err := store.Recycle(anon); err != nil {
				t.Fatalf("Recycle(anonymous) failed: %v", err)
			}
		}
		obj, errCode := store.DirectTxn().CreateObject([]types.ObjID{types.ObjNothing}, 0, false)
		if errCode != types.E_NONE {
			t.Fatalf("CreateObject failed: %v", errCode)
		}
		if next := store.LowestFreeID(); next <= obj {
			t.Errorf("recycled anon %v: LowestFreeID = %d, want above #%d (anon is #%d)", recycleAnon, next, obj, anon)
		}
	}
}

func TestStorePendingFinalizationsSnapshot(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(9, 9)); err != nil {
		t.Fatalf("add numbered object: %v", err)
	}
	for _, id := range []types.ObjID{LoadedAnonymousIdentity(10), LoadedAnonymousIdentity(12)} {
		builder := NewObjectBuilder(id)
		builder.SetAnonymous(true)
		store.AddAnonymous(builder.Build())
	}

	loaded := []types.Value{types.NewAnon(LoadedAnonymousIdentity(10))}
	store.SetPendingFinalizations(loaded)
	loaded[0] = types.NewAnon(LoadedAnonymousIdentity(11))

	store.AppendPendingFinalizations([]types.Value{
		types.NewAnon(LoadedAnonymousIdentity(10)),
		types.NewAnon(LoadedAnonymousIdentity(12)),
	})

	snapshot := store.Snapshot()
	if got, want := len(snapshot.PendingFinalizations), 2; got != want {
		t.Fatalf("len(PendingFinalizations) = %d, want %d", got, want)
	}
	// The snapshot names the anonymous objects by their serialization ids,
	// numbered above max_object() (#9).
	if got, want := snapshot.PendingFinalizations[0].String(), types.NewAnon(10).String(); got != want {
		t.Errorf("PendingFinalizations[0] = %s, want %s", got, want)
	}
	if got, want := snapshot.PendingFinalizations[1].String(), types.NewAnon(11).String(); got != want {
		t.Errorf("PendingFinalizations[1] = %s, want %s", got, want)
	}

	snapshot.PendingFinalizations[0] = types.NewAnon(LoadedAnonymousIdentity(99))
	nextSnapshot := store.Snapshot()
	if got, want := nextSnapshot.PendingFinalizations[0].String(), types.NewAnon(10).String(); got != want {
		t.Errorf("mutating snapshot changed store: got %s, want %s", got, want)
	}
}

func TestAppendPendingFinalizationsPromotesCoveringRootAndPreservesDistinctValues(t *testing.T) {
	store := NewStore()
	root := NewObjectBuilder(0)
	root.SetOwner(0)
	root.SetLocation(types.ObjNothing)
	if err := store.Add(root.Build()); err != nil {
		t.Fatalf("add root: %v", err)
	}

	leaf, errCode := store.DirectTxn().CreateObject(nil, 0, true)
	if errCode != types.E_NONE {
		t.Fatalf("create leaf: %v", errCode)
	}
	head, errCode := store.DirectTxn().CreateObject(nil, 0, true)
	if errCode != types.E_NONE {
		t.Fatalf("create head: %v", errCode)
	}
	if errCode := store.DirectTxn().DefineProperty(head, "next", NewProperty(types.NewAnon(leaf), 0, PropRead, false, true)); errCode != types.E_NONE {
		t.Fatalf("define head.next: %v", errCode)
	}

	distinct := types.NewStr("distinct pending value")
	store.SetPendingFinalizations([]types.Value{types.NewAnon(leaf), distinct})
	store.AppendPendingFinalizations([]types.Value{types.NewAnon(head)})

	store.mu.RLock()
	got := cloneValues(store.pendingFinalizations)
	store.mu.RUnlock()
	if len(got) != 2 {
		t.Fatalf("pending finalizations = %v, want covering root plus distinct value", got)
	}
	if !got[0].Equal(distinct) || !got[1].Equal(types.NewAnon(head)) {
		t.Fatalf("pending finalizations = %v, want [%v %v]", got, distinct, types.NewAnon(head))
	}
}

func TestNewObject(t *testing.T) {
	obj := NewObject(5, 10)

	if obj.id != 5 {
		t.Errorf("ID = %d, want 5", obj.id)
	}

	if obj.owner != 10 {
		t.Errorf("Owner = %d, want 10", obj.owner)
	}

	if obj.location != types.ObjNothing {
		t.Errorf("Location = %d, want %d (nothing)", obj.location, types.ObjNothing)
	}

	if obj.properties.count() != 0 {
		t.Errorf("Properties len = %d, want 0", obj.properties.count())
	}

	if len(obj.verbList) != 0 {
		t.Errorf("Verbs len = %d, want 0", len(obj.verbList))
	}

	// Check default flags (not readable or writable per MOO semantics)
	if obj.flags.Has(FlagRead) {
		t.Error("FlagRead should not be set by default")
	}
	if obj.flags.Has(FlagWrite) {
		t.Error("FlagWrite should not be set by default")
	}
}

func TestObjectFlags(t *testing.T) {
	var flags ObjectFlags = 0

	// Set flags
	flags = flags.Set(FlagUser)
	if !flags.Has(FlagUser) {
		t.Error("FlagUser not set")
	}

	flags = flags.Set(FlagProgrammer)
	if !flags.Has(FlagProgrammer) {
		t.Error("FlagProgrammer not set")
	}

	// Clear flag
	flags = flags.Clear(FlagUser)
	if flags.Has(FlagUser) {
		t.Error("FlagUser still set after clear")
	}

	// Programmer should still be set
	if !flags.Has(FlagProgrammer) {
		t.Error("FlagProgrammer cleared incorrectly")
	}
}

func TestPropertyPermsString(t *testing.T) {
	tests := []struct {
		perms PropertyPerms
		want  string
	}{
		{0, ""},
		{PropRead, "r"},
		{PropWrite, "w"},
		{PropChown, "c"},
		{PropRead | PropWrite, "rw"},
		{PropRead | PropWrite | PropChown, "rwc"},
		{PropWrite | PropChown, "wc"},
	}

	for _, tt := range tests {
		got := tt.perms.String()
		if got != tt.want {
			t.Errorf("PropertyPerms(%d).String() = %q, want %q", tt.perms, got, tt.want)
		}
	}
}

func TestPropertyNamesAreCaseInsensitiveForLookup(t *testing.T) {
	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add() failed: %v", err)
	}

	if errCode := store.DirectTxn().DefineProperty(0, "CaseProbe", NewProperty(types.NewInt(42), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty() failed: %v", errCode)
	}

	prop, errCode := store.DirectTxn().FindProperty(0, "caseprobe")
	if errCode != types.E_NONE {
		t.Fatalf("FindProperty() failed: %v", errCode)
	}
	// The properties map is keyed canonically (lowercase); FindProperty
	// reports the canonical key. Display case is preserved where Toast
	// surfaces it — the defined-name listing (propOrder) — asserted below.
	if prop.Name != "caseprobe" {
		t.Fatalf("FindProperty() name = %q, want canonical caseprobe", prop.Name)
	}
	if names, errCode := store.DirectTxn().DefinedPropertyNames(0); errCode != types.E_NONE || len(names) != 1 || names[0] != "CaseProbe" {
		t.Fatalf("DefinedPropertyNames() = %v (err=%v), want [CaseProbe]", names, errCode)
	}
	if got := prop.Value.Int(); prop.Value.Type() != types.TYPE_INT || got != 42 {
		t.Fatalf("FindProperty() value = %d, want 42", got)
	}

	if _, ok, errCode := store.DirectTxn().LocalProperty(0, "CASEPROBE"); errCode != types.E_NONE || !ok {
		t.Fatalf("LocalProperty() ok=%v err=%v, want ok", ok, errCode)
	}

	if errCode := store.DirectTxn().SetPropertyValue(0, "CASEPROBE", types.NewInt(99)); errCode != types.E_NONE {
		t.Fatalf("SetPropertyValue() failed: %v", errCode)
	}
	prop, errCode = store.DirectTxn().FindProperty(0, "caseprobe")
	if errCode != types.E_NONE {
		t.Fatalf("FindProperty() after set failed: %v", errCode)
	}
	if got := prop.Value.Int(); prop.Value.Type() != types.TYPE_INT || got != 99 {
		t.Fatalf("SetPropertyValue() value = %d, want 99", got)
	}

	perms := PropRead
	if errCode := store.DirectTxn().SetPropertyInfo(0, "caseprobe", nil, &perms); errCode != types.E_NONE {
		t.Fatalf("SetPropertyInfo() failed: %v", errCode)
	}
	prop, errCode = store.DirectTxn().FindProperty(0, "CASEPROBE")
	if errCode != types.E_NONE {
		t.Fatalf("FindProperty() after info failed: %v", errCode)
	}
	if prop.Perms != PropRead {
		t.Fatalf("SetPropertyInfo() perms = %v, want %v", prop.Perms, PropRead)
	}

	if errCode := store.DirectTxn().DefineProperty(0, "caseprobe", NewProperty(types.NewInt(1), 0, PropRead, false, true)); errCode != types.E_INVARG {
		t.Fatalf("DefineProperty() duplicate = %v, want E_INVARG", errCode)
	}

	if errCode := store.DirectTxn().DeleteDefinedProperty(0, "CASEPROBE"); errCode != types.E_NONE {
		t.Fatalf("DeleteDefinedProperty() failed: %v", errCode)
	}
	if _, errCode := store.DirectTxn().FindProperty(0, "caseprobe"); errCode != types.E_PROPNF {
		t.Fatalf("FindProperty() after delete = %v, want E_PROPNF", errCode)
	}
}

// Toast db_change_parents (db_objects.cc:1086-1115) moves an anonymous object
// between its parents' anonymous_objects entries and never touches children.
func TestChangeParentsAnonymousMovesAnonymousChildren(t *testing.T) {
	s, ids := immutFixture(t, 2)
	p, q := ids[0], ids[1]
	anon, ec := s.DirectTxn().CreateObject([]types.ObjID{p}, 0, true)
	if ec != types.E_NONE {
		t.Fatalf("CreateObject anonymous: %v", ec)
	}

	if ec := s.ChangeParents(anon, []types.ObjID{q}); ec != types.E_NONE {
		t.Fatalf("ChangeParents: %v", ec)
	}

	tx := s.DirectTxn()
	for _, id := range []types.ObjID{p, q} {
		children, ec := tx.Children(id)
		if ec != types.E_NONE {
			t.Fatalf("Children(#%d): %v", id, ec)
		}
		if len(children) != 0 {
			t.Errorf("Children(#%d) = %v, want none", id, children)
		}
	}
	if got, _ := tx.AnonymousChildren(p); len(got) != 0 {
		t.Errorf("AnonymousChildren(old parent) = %v, want none", got)
	}
	if got, _ := tx.AnonymousChildren(q); !slices.Equal(got, []types.ObjID{anon}) {
		t.Errorf("AnonymousChildren(new parent) = %v, want [%v]", got, anon)
	}
}

// TestSnapshotIncludesRuntimeAnonymousObject checks that an anonymous object
// created at runtime and referenced from a numbered object's property is in
// the store's Snapshot, and that the reference is not rewritten to NOTHING.
// Without it a checkpoint would lose the object.
func TestSnapshotIncludesRuntimeAnonymousObject(t *testing.T) {
	s := NewStore()

	// #0: a regular object that will hold a reference to the anonymous object
	if err := s.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add #0: %v", err)
	}

	// Create an anonymous object at runtime (as the VM would do)
	anonID, ec := s.DirectTxn().CreateObject([]types.ObjID{0}, 0, true /*anonymous*/)
	if ec != types.E_NONE {
		t.Fatalf("CreateObject anonymous: %v", ec)
	}

	// Store a reference to the anon object in #0's property so it is
	// reference-reachable from a non-anonymous object (required for serialisation).
	anonRef := types.NewAnon(anonID)
	if ec := s.DirectTxn().DefineProperty(0, "anon_ref", NewProperty(anonRef, 0, PropRead|PropWrite, false, true)); ec != types.E_NONE {
		t.Fatalf("DefineProperty anon_ref: %v", ec)
	}

	snap := s.Snapshot()

	if len(snap.AnonymousObjects) == 0 {
		t.Errorf("runtime-created anonymous object #%d is absent from snapshot (data loss at checkpoint); AnonymousObjects=%v",
			anonID, snap.AnonymousObjects)
	}

	so, ok := snap.Objects[0]
	if !ok {
		t.Fatal("snapshot missing #0")
	}
	refProp, hasProp := so.Property("anon_ref")
	if !hasProp {
		t.Fatal("snapshot #0 missing anon_ref property")
	}
	rv := refProp.Value
	if (rv.Type() != types.TYPE_OBJ && rv.Type() != types.TYPE_ANON) || rv.ID() == types.ObjNothing {
		t.Errorf("snapshot rewrote anon_ref to NOTHING; got %v", refProp.Value)
	}
}
