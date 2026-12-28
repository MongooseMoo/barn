//go:build changecheck

package store

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/types"
)

// Each case bypasses the records the way a forgotten path would.
func TestChangeCheckReportsUnrecordedChanges(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(*Store)
		want   string
	}{
		"clock step": {func(s *Store) { s.clock.Store(s.clock.Load() + 1) }, "not all recorded"},
		"image without a clock step": {func(s *Store) {
			img := *s.load(1)
			s.dir.slot(1).ptr.Store(&img)
		}, "was not recorded"},
		"edit of a published image": {func(s *Store) { s.load(1).name = "edited" }, "was edited after"},
		"max_object":                {func(s *Store) { s.ids.max.Store(0) }, "max_object() is 0"},
		"task row": {func(s *Store) {
			shard := s.tasks.shard(7)
			shard.mu.Lock()
			shard.putLocked(7, TaskRow{Status: TaskRowRunning}, 0)
			shard.mu.Unlock()
		}, "task 7 has row version"},
		"waif": {func(s *Store) {
			w := types.NewWaif(1, 0)
			s.RegisterWaif(1, w)
			w.WaifImageAt(s.waifs.domain, s.clock.Load())
			w.PublishWaifImage(s.waifs.domain, s.clock.Load(), nil, nil, false)
			t.Cleanup(func() { _ = w.WaifIdentity() })
		}, "has an image at"},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := changeStore(t)
			var got string
			s.checker.report = func(m string) { got = m }
			s.checkChanges()
			if got != "" {
				t.Fatalf("reported before the change: %s", got)
			}
			tt.change(s)
			s.checkChanges()
			if !strings.Contains(got, tt.want) {
				t.Errorf("reported %q, want %q", got, tt.want)
			}
		})
	}
}

// A row change holds its shard and then the checker's lock.
func TestChangeCheckBesideTaskRows(t *testing.T) {
	s, _ := changeStore(t)
	s.checker.report = func(m string) { t.Error(m) }
	var wg sync.WaitGroup
	for id := int64(1); id <= 4; id++ {
		wg.Go(func() {
			for range 2000 {
				s.PutTaskRow(id, TaskRow{Status: TaskRowRunning})
				s.RemoveTaskRow(id)
			}
		})
	}
	wg.Go(func() {
		for range 2000 {
			s.checkChanges()
		}
	})
	wg.Wait()
}

// A large store is compared one part at a time, and every part gets its turn.
func TestChangeCheckLargeStore(t *testing.T) {
	for _, id := range []types.ObjID{0, 1, 63, 64, 250} {
		s, _ := changeStore(t)
		for s.maxObjectID() < 300 {
			if err := s.Add(NewObject(s.maxObjectID()+1, 0)); err != nil {
				t.Fatal(err)
			}
		}
		var got string
		s.checker.report = func(m string) { got = m }
		pass := func() {
			for range checkParts {
				s.checker.next = time.Time{}
				s.checkChanges()
			}
		}
		if pass(); got != "" {
			t.Fatalf("reported before the change: %s", got)
		}
		s.load(id).name = "edited"
		if pass(); !strings.Contains(got, "was edited after") {
			t.Errorf("#%d: reported %q", id, got)
		}
	}
}
