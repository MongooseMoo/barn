package store

import (
	"fmt"
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestAnonymousChildMembershipSnapshotsPreserveAttachmentOrder(t *testing.T) {
	s := oneBodyStore(t)
	live := s.DirectTxn()
	original := make([]types.ObjID, 64)
	for i := range original {
		var errCode types.ErrorCode
		original[i], errCode = live.CreateObject([]types.ObjID{0}, 0, true)
		if errCode != types.E_NONE {
			t.Fatal(errCode)
		}
	}
	old := s.BeginSnapshot(0)
	defer old.Release()

	if err := s.Recycle(original[10]); err != nil {
		t.Fatal(err)
	}
	// Detaching and attaching an earlier ID puts it last in traversal order.
	if ec := s.ChangeParents(original[3], nil); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := s.ChangeParents(original[3], []types.ObjID{0}); ec != types.E_NONE {
		t.Fatal(ec)
	}
	want := append(slices.Clone(original[:3]), original[4:10]...)
	want = append(want, original[11:]...)
	want = append(want, original[3])
	if got, ec := old.AnonymousChildren(0); ec != types.E_NONE || !slices.Equal(got, original) {
		t.Fatalf("old children %v, %v; want %v", got, ec, original)
	}
	if got, ec := live.AnonymousChildren(0); ec != types.E_NONE || !slices.Equal(got, want) {
		t.Fatalf("live children %v, %v; want %v", got, ec, want)
	}
}

func TestAnonymousChildCreationKeepsUnreadParentSnapshot(t *testing.T) {
	s := oneBodyStore(t)
	live := s.DirectTxn()
	old := s.BeginSnapshot(0)
	defer old.Release()

	anon, ec := live.CreateObject([]types.ObjID{0}, 0, true)
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	if got, ec := old.AnonymousChildren(0); ec != types.E_NONE || len(got) != 0 {
		t.Fatalf("old parent membership = %v, %v; want empty", got, ec)
	}
	if got, ec := live.AnonymousChildren(0); ec != types.E_NONE || !slices.Equal(got, []types.ObjID{anon}) {
		t.Fatalf("live parent membership = %v, %v; want [%d]", got, ec, anon)
	}
}

func TestRecycleAnonymousDropsLiveMembershipAndImage(t *testing.T) {
	s := oneBodyStore(t)
	direct := s.DirectTxn()
	anon, ec := direct.CreateObject([]types.ObjID{0}, 0, true)
	if ec != types.E_NONE {
		t.Fatalf("create anonymous: %v", ec)
	}
	touched, untouched := s.BeginSnapshot(0), s.BeginSnapshot(0)
	defer touched.Release()
	defer untouched.Release()
	if !touched.Valid(anon) {
		t.Fatal("anonymous object was missing before recycle")
	}
	if err := s.Recycle(anon); err != nil {
		t.Fatalf("recycle anonymous: %v", err)
	}
	if ids, ec := direct.AnonymousChildren(0); ec != types.E_NONE || len(ids) != 0 {
		t.Errorf("live parent list = %v, %v; want no children", ids, ec)
	}
	if ids, ec := untouched.AnonymousChildren(0); ec != types.E_NONE || !slices.Equal(ids, []types.ObjID{anon}) {
		t.Errorf("historical parent list = %v, %v; want [%d]", ids, ec, anon)
	}
	if direct.Valid(anon) || !touched.Valid(anon) || untouched.Valid(anon) {
		t.Error("recycle changed validity outside the existing snapshot rules")
	}
	later := s.BeginSnapshot(0)
	defer later.Release()
	for _, tc := range []struct {
		name string
		tx   *StoreTxn
		want types.ErrorCode
	}{
		{"live", direct, types.E_INVARG},
		{"historical touched", touched, types.E_NONE},
		{"historical untouched", untouched, types.E_INVIND},
		{"snapshot after recycle", later, types.E_INVARG},
	} {
		if ec := tc.tx.ObjectExists(anon); ec != tc.want {
			t.Errorf("%s ObjectExists = %v; want %v", tc.name, ec, tc.want)
		}
	}
	if len(s.history.anonymousRetiredAt) != 1 {
		t.Error("retirement timestamp not retained for older snapshots")
	}
	touched.Release()
	untouched.Release()
	if s.history.anonymousRetiredAt != nil || s.history.anonymousRetired != nil || s.history.anonymousDue.Load() != 0 {
		t.Error("retirement metadata survived the last older snapshot")
	}
	if ec := later.ObjectExists(anon); ec != types.E_INVARG {
		t.Errorf("ObjectExists after timestamp expires = %v; want E_INVARG", ec)
	}
	if _, retained := s.anonObjects[anon]; retained {
		t.Error("recycled image remains in the live anonymous registry")
	}
	if candidates := s.UnreachableAnonymousValues(nil, nil); len(candidates) != 0 {
		t.Errorf("recycled object returned as GC candidate: %v", candidates)
	}
	if err := s.Recycle(anon); fmt.Sprint(err) != fmt.Sprintf("object #%d already recycled", anon) {
		t.Errorf("second recycle = %v; want already recycled", err)
	}
	if err := s.AddAnonymous(NewObject(anon, 0)); err == nil {
		t.Error("a retired identity was accepted again")
	}
	if next, ec := direct.CreateObject(nil, 0, true); ec != types.E_NONE || next <= anon {
		t.Errorf("next anonymous identity = %d, %v; want above %d", next, ec, anon)
	}
}

func TestIssuedAnonymousRangesPreserveSparseLoadsAndCompactRuntimeChurn(t *testing.T) {
	s := NewStore()
	direct := s.DirectTxn()
	for _, serial := range []types.ObjID{12, 3, 6, 5, 4} {
		id := LoadedAnonymousIdentity(serial)
		if err := s.AddAnonymous(NewObject(id, 0)); err != nil {
			t.Fatalf("load identity %d: %v", id, err)
		}
	}
	missing := LoadedAnonymousIdentity(7)
	if err := s.Recycle(missing); fmt.Sprint(err) != fmt.Sprintf("object #%d does not exist", missing) {
		t.Errorf("recycle unloaded identity = %v; want missing", err)
	}
	for i := 0; i < 6; i++ {
		if _, ec := direct.CreateObject(nil, 0); ec != types.E_NONE {
			t.Fatalf("create numbered: %v", ec)
		}
		id, ec := direct.CreateObject(nil, 0, true)
		if ec != types.E_NONE {
			t.Fatalf("create anonymous: %v", ec)
		}
		if i%2 == 0 {
			if err := s.Recycle(id); err != nil {
				t.Fatalf("recycle anonymous: %v", err)
			}
		}
	}
	want := []anonymousIDRange{
		{LoadedAnonymousIdentity(3), LoadedAnonymousIdentity(6)},
		{LoadedAnonymousIdentity(12), LoadedAnonymousIdentity(18)},
	}
	if got := s.ids.issuedAnonymous; !slices.Equal(got, want) {
		t.Errorf("issued anonymous ranges = %v; want %v", got, want)
	}
}

// Issue #946: anonymous identities came from the numbered id counter, so
// reset_max_object() let a later create() take a live anonymous object's id,
// and every reference to the old object then named the new one. A Toast
// anonymous object has no number (objects.cc bf_create, db_make_anonymous),
// so creating one takes no number either; the expected results are the Toast
// results of moo-conformance-tests builtins/anonymous_identity_numbering.yaml.
func TestAnonymousIdentitiesNeverMeetNumberedIDs(t *testing.T) {
	s := NewStore()
	txn := s.DirectTxn()
	create := func(anonymous bool) types.ObjID {
		t.Helper()
		id, errCode := txn.CreateObject(nil, 0, anonymous)
		if errCode != types.E_NONE {
			t.Fatalf("create(anonymous=%v): %v", anonymous, errCode)
		}
		return id
	}

	a := create(false)
	anon := create(true)
	c := create(false)
	if c != a+1 || txn.MaxObject() != c {
		t.Fatalf("numbered creates around an anonymous create = #%d, #%d, max_object #%d; want consecutive ids", a, c, txn.MaxObject())
	}
	if anon < AnonymousIdentityBase {
		t.Fatalf("anonymous identity #%d is a numbered id", anon)
	}

	if err := s.Recycle(c); err != nil {
		t.Fatal(err)
	}
	s.ResetMaxObject()
	for _, anonymous := range []bool{true, true, false, false} {
		if id := create(anonymous); id == anon {
			t.Fatalf("create(anonymous=%v) after reset_max_object() took live anonymous #%d", anonymous, anon)
		}
	}
	if !txn.Valid(anon) {
		t.Fatalf("anonymous #%d is no longer valid", anon)
	}
}

// A loaded anonymous object is named by its serialization id in its file
// only. Its identity is apart from the numbered ids, so it raises neither
// max_object() nor the next numbered id, as in Toast, where the next create()
// after a restart is one past the saved max_object().
func TestLoadedAnonymousObjectTakesNoNumber(t *testing.T) {
	s := NewStore()
	if err := s.Add(NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	builder := NewObjectBuilder(LoadedAnonymousIdentity(1))
	builder.SetAnonymous(true)
	s.AddAnonymous(builder.Build())
	if got := s.NextID(); got != 1 {
		t.Fatalf("next numbered id after loading anonymous serial #1 = #%d, want #1", got)
	}
	if !s.DirectTxn().Valid(LoadedAnonymousIdentity(1)) {
		t.Fatal("loaded anonymous object is not valid under its identity")
	}
	id, errCode := s.DirectTxn().CreateObject(nil, 0, true)
	if errCode != types.E_NONE || id <= LoadedAnonymousIdentity(1) {
		t.Fatalf("anonymous create after load = #%d, %v; want an identity past the loaded one", id, errCode)
	}
}

func TestAddAnonymousPreservesPublishedObject(t *testing.T) {
	s := NewStore()
	id := LoadedAnonymousIdentity(1)
	parents := []types.ObjID{0}
	original := NewObjectBuilder(id)
	original.SetName("original")
	original.SetParents(parents)
	if err := s.AddAnonymous(original.Build()); err != nil {
		t.Fatal(err)
	}

	parents[0] = 42
	if got := s.anonObjects[id].parents[0]; got != 0 {
		t.Errorf("caller changed published parent to #%d, want #0", got)
	}

	duplicate := NewObjectBuilder(id)
	duplicate.SetName("duplicate")
	if err := s.AddAnonymous(duplicate.Build()); err == nil {
		t.Error("adding a duplicate anonymous identity succeeded")
	}
	if got := s.anonObjects[id].name; got != "original" {
		t.Errorf("duplicate changed published object to %q, want original", got)
	}
}
