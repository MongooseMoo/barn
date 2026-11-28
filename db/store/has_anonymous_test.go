package store

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func requireHasAnonymous(t *testing.T, s *Store, step string, minID types.ObjID, want bool) {
	t.Helper()
	if got := s.HasAnonymousAtOrAbove(minID); got != want {
		t.Fatalf("%s: HasAnonymousAtOrAbove(%d) = %v, want %v", step, minID, got, want)
	}
}

func addDirectoryAnonymous(t *testing.T, s *Store, id types.ObjID) {
	t.Helper()
	builder := NewObjectBuilder(id)
	builder.SetAnonymous(true)
	builder.SetLocation(types.ObjNothing)
	requireNoError(t, "add directory anonymous", s.Add(builder.Build()))
}

func TestHasAnonymousAtOrAboveNumberedOnly(t *testing.T) {
	s := numberedStore(t, 10)
	for _, minID := range []types.ObjID{0, 5, 9, s.NextAnonymousID()} {
		requireHasAnonymous(t, s, "numbered only", minID, false)
	}
}

// Loaded and runtime-created anonymous objects live in s.anonObjects.
func TestHasAnonymousAtOrAboveOutOfBand(t *testing.T) {
	s := numberedStore(t, 3)
	builder := NewObjectBuilder(LoadedAnonymousIdentity(4))
	builder.SetAnonymous(true)
	s.AddAnonymous(builder.Build())
	loaded := LoadedAnonymousIdentity(4)
	requireHasAnonymous(t, s, "loaded", 0, true)
	requireHasAnonymous(t, s, "loaded", loaded, true)
	requireHasAnonymous(t, s, "loaded", loaded+1, false)

	floor := s.NextAnonymousID()
	requireHasAnonymous(t, s, "before create", floor, false)
	created, ec := s.DirectTxn().CreateObject(nil, 0, true)
	if ec != types.E_NONE {
		t.Fatalf("create anonymous: %v", ec)
	}
	requireHasAnonymous(t, s, "created", floor, true)
	requireHasAnonymous(t, s, "created", created+1, false)

	requireNoError(t, "recycle created", s.Recycle(created))
	requireHasAnonymous(t, s, "created recycled", floor, false)
	requireHasAnonymous(t, s, "created recycled", loaded, true)
}

// An anonymous object added through Add lives in the numbered directory; the
// scan must find one above the floor even when another below it comes first.
func TestHasAnonymousAtOrAboveDirectory(t *testing.T) {
	s := numberedStore(t, 3)
	addDirectoryAnonymous(t, s, 3)
	addDirectoryAnonymous(t, s, 7)
	if got := s.dirAnonymous.Load(); got != 2 {
		t.Fatalf("dirAnonymous = %d, want 2", got)
	}
	requireHasAnonymous(t, s, "directory", 0, true)
	requireHasAnonymous(t, s, "directory", 4, true)
	requireHasAnonymous(t, s, "directory", 7, true)
	requireHasAnonymous(t, s, "directory", 8, false)
	if got := s.AnonymousRecycleCandidates(map[types.ObjID]struct{}{}, 4); len(got) != 1 || got[0] != 7 {
		t.Fatalf("AnonymousRecycleCandidates(4) = %v, want [7]", got)
	}

	requireNoError(t, "recycle #7", s.Recycle(7))
	requireHasAnonymous(t, s, "#7 recycled", 4, false)
	requireHasAnonymous(t, s, "#7 recycled", 3, true)
}

// Republishing a slot keeps the count of anonymous directory images exact.
func TestDirAnonymousCountFollowsPublication(t *testing.T) {
	s := numberedStore(t, 2)
	addDirectoryAnonymous(t, s, 2)
	s.mu.Lock()
	defer s.mu.Unlock()
	plain := NewObject(2, 0)
	s.publishLocked(2, plain)
	if got := s.dirAnonymous.Load(); got != 0 {
		t.Fatalf("after numbered image: dirAnonymous = %d, want 0", got)
	}
	anon := NewObject(2, 0)
	anon.anonymous = true
	s.publishLocked(2, anon)
	s.publishLocked(2, anon)
	if got := s.dirAnonymous.Load(); got != 1 {
		t.Fatalf("after anonymous image twice: dirAnonymous = %d, want 1", got)
	}
	s.publishLocked(9, NewObject(9, 0))
	if got := s.dirAnonymous.Load(); got != 1 {
		t.Fatalf("after new numbered slot: dirAnonymous = %d, want 1", got)
	}
}
