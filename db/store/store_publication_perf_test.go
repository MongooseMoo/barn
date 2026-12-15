package store

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/types"
)

func TestAnonymousPublicationWithConcurrentStoreReader(t *testing.T) {
	s, _ := immutFixture(t, 0)
	live := s.DirectTxn()
	var id types.ObjID
	// Hold a read shard throughout each operation. A publisher that needs
	// the entire store has to wait for this unrelated reader.
	run := func(label string, op func() error) {
		t.Helper()
		done := make(chan error, 1)
		s.mu.RLockShard(19)
		go func() { done <- op() }()
		select {
		case err := <-done:
			s.mu.RUnlockShard(19)
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(3 * time.Second):
			s.mu.RUnlockShard(19)
			t.Fatalf("%s waited for an unrelated reader (%v)", label, <-done)
		}
	}
	run("create", func() error {
		var ec types.ErrorCode
		id, ec = live.CreateObject([]types.ObjID{0}, 0, true)
		if ec != types.E_NONE {
			return fmt.Errorf("create: %v", ec)
		}
		return nil
	})
	if id < AnonymousIdentityBase || s.load(id) != nil || live.MaxObject() != 0 {
		t.Fatalf("anonymous object %d took a numbered slot", id)
	}
	old := s.BeginSnapshot(0)
	defer old.Release()
	writer := s.BeginSnapshot(0)
	defer writer.Release()
	requireNone(t, "stage", writer.SetObjectName(id, "later"))
	run("commit", func() error {
		if ec := writer.Commit(); ec != types.E_NONE {
			return fmt.Errorf("commit: %v", ec)
		}
		return nil
	})
	if name, ec := old.ObjectName(id); ec != types.E_NONE || name != "" {
		t.Fatalf("unread old image: %q, %v", name, ec)
	}
	if name, ec := live.ObjectName(id); ec != types.E_NONE || name != "later" {
		t.Fatalf("published image: %q, %v", name, ec)
	}
	run("recycle", func() error { return s.Recycle(id) })
	if live.Valid(id) || !old.Valid(id) {
		t.Fatal("recycle changed the wrong view")
	}
}

func TestAnonymousImageImmutableThroughCoarseEdits(t *testing.T) {
	s, ids := immutFixture(t, 1)
	id, ec := s.DirectTxn().CreateObject([]types.ObjID{0}, 0, true)
	requireNone(t, "create", ec)
	before := s.liveObjectLocked(id)
	requireNone(t, "chparent", s.ChangeParents(id, ids))
	after := s.liveObjectLocked(id)
	if before == after || before.parents[0] != 0 || after.parents[0] != ids[0] {
		t.Fatal("chparent mutated published image")
	}
	if err := s.Recycle(ids[0]); err != nil {
		t.Fatal(err)
	}
	if after.parents[0] != ids[0] || len(s.liveObjectLocked(id).parents) != 0 {
		t.Fatal("parent recycle mutated published child")
	}
}

func TestAnonymousLifecycleRacingReaders(t *testing.T) {
	s, _ := immutFixture(t, 0)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			for range 100 {
				if i%2 == 0 {
					id, ec := s.DirectTxn().CreateObject([]types.ObjID{0}, 0, true)
					if ec != types.E_NONE {
						t.Error(ec)
						return
					}
					if err := s.Recycle(id); err != nil {
						t.Error(err)
						return
					}
					continue
				}
				tx := s.BeginSnapshot(0)
				if ids, ec := tx.AnonymousChildren(0); ec == types.E_NONE {
					for _, id := range ids {
						_ = tx.ObjectExists(id)
					}
				} else {
					t.Error(ec)
				}
				tx.Release()
				s.AllWithAnonymous()
				s.AnonymousRecycleCandidates(nil, 0)
			}
		})
	}
	wg.Wait()
	if ids, ec := s.DirectTxn().AnonymousChildren(0); ec != types.E_NONE || len(ids) != 0 || s.HasAnonymousAtOrAbove(0) {
		t.Fatalf("anonymous objects survived: %v, %v", ids, ec)
	}
}

func TestVerbIDPositionAfterDeletion(t *testing.T) {
	b := NewObjectBuilder(0)
	for i := range 300 {
		b.AppendVerb(NewVerb([]string{fmt.Sprint(i)}, 0, VerbExecute, VerbArgs{}, nil))
	}
	obj := b.Build()
	gone, tail := obj.verbList[99], obj.verbList[299]
	if got := obj.verbByID(tail.id); got != tail {
		t.Fatal("missing tail before deletion")
	}
	deleteVerbAtIndex(obj, 99)
	if obj.verbByID(gone.id) != nil || obj.verbByID(tail.id) != tail {
		t.Fatal("deleted or shifted verb resolved to an incorrect identity")
	}
	// An out-of-date position must never cause validation of a different id.
	obj.verbIdx.byID[tail.id] = 0
	if obj.verbByID(tail.id) != tail {
		t.Fatal("stale index bypassed identity check")
	}
}

func TestSharedMemoReplacementAllocations(t *testing.T) {
	s := NewStore()
	vk, pk := verbResolveKey{name: "look"}, propResolveKey{name: "name"}
	verb, prop := &verbDispatchMemoEntry{}, &propMemoEntry{}
	if n := testing.AllocsPerRun(100, func() {
		s.dispatch.put(vk, verb)
		s.props.put(pk, prop)
	}); n != 0 {
		t.Fatalf("shared memo replacements allocated %.0f times", n)
	}
}

func BenchmarkStorePublication(b *testing.B) {
	s, _ := immutFixture(b, 0)
	live := s.DirectTxn()
	id, ec := live.CreateObject([]types.ObjID{0}, 0, true)
	if ec != types.E_NONE {
		b.Fatal(ec)
	}
	b.Run("AnonymousRead", func(b *testing.B) {
		for b.Loop() {
			if !live.Valid(id) {
				b.Fatal(id)
			}
		}
	})
	b.Run("AnonymousLifecycle", func(b *testing.B) {
		for b.Loop() {
			anon, ec := live.CreateObject([]types.ObjID{0}, 0, true)
			if ec != types.E_NONE {
				b.Fatal(ec)
			}
			if err := s.Recycle(anon); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Validate300Verbs", func(b *testing.B) {
		s := NewStore()
		builder := NewObjectBuilder(1)
		for i := range 300 {
			builder.AppendVerb(NewVerb([]string{fmt.Sprint(i)}, 0, VerbExecute, VerbArgs{}, nil))
		}
		if err := s.Add(builder.Build()); err != nil {
			b.Fatal(err)
		}
		tx := s.BeginSnapshot(0)
		defer tx.Release()
		for i := range 300 {
			if _, ec := tx.VerbByIndex(1, i); ec != types.E_NONE {
				b.Fatal(ec)
			}
		}
		for b.Loop() {
			ec := types.E_NONE
			tx.validateVerbReadsLocked(&ec)
			if ec != types.E_NONE {
				b.Fatal(ec)
			}
		}
	})
	b.Run("ReplaceMemos", func(b *testing.B) {
		vk, pk := verbResolveKey{name: "look"}, propResolveKey{name: "name"}
		verb, prop := &verbDispatchMemoEntry{}, &propMemoEntry{}
		for b.Loop() {
			s.dispatch.put(vk, verb)
			s.props.put(pk, prop)
		}
	})
}
