//go:build changecheck

package store

import (
	"fmt"
	"hash/maphash"
	"os"
	"runtime/debug"
	"sync"
	"time"

	"github.com/MongooseMoo/barn/types"
)

// smallCheck is the most objects a store may have to be compared in full after
// every change. A larger one is compared one part of checkParts at a time, so
// that no task waits long, and for at most a twentieth of the time.
const (
	smallCheck = 200
	checkParts = 64
)

// changeChecker rebuilds from the change records alone what the store holds,
// and compares.
type changeChecker struct {
	mu      sync.Mutex
	through uint64            // every clock value up to here was recorded
	ahead   map[uint64]uint64 // later records: first value -> last
	objects map[types.ObjID]checkedObject
	waifs   map[types.WaifIdentity]uint64
	tasks   map[int64]uint64
	max     types.ObjID
	pending int
	next    time.Time
	part    int
	longest time.Duration // of the parts compared since the last full round
	failed  bool
	report  func(string) // tests of the checker replace it
}

type checkedObject struct {
	image *Object
	print uint64
}

var changeSeed = maphash.MakeSeed()

func (s *Store) startChangeCheck() {
	c := &changeChecker{
		ahead: make(map[uint64]uint64), objects: make(map[types.ObjID]checkedObject),
		waifs: make(map[types.WaifIdentity]uint64), tasks: make(map[int64]uint64), max: -1,
		report: reportChangeFailure,
	}
	s.checker = c
	s.setHeldLocked() // the store is still private to NewStore
}

func reportChangeFailure(message string) {
	message = fmt.Sprintf("CHANGE CHECK FAILED: %s\n%s\n", message, debug.Stack())
	fmt.Fprint(os.Stderr, message)
	appendChangeReport(message)
}

func appendChangeReport(message string) {
	if path := os.Getenv("BARN_CHANGE_CHECK_REPORT"); path != "" {
		if f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			_, _ = f.WriteString(message)
			_ = f.Close()
		}
	}
}

func (c *changeChecker) fail(format string, args ...any) {
	if !c.failed { // the first difference causes the later ones
		c.failed = true
		c.report(fmt.Sprintf(format, args...))
	}
}

func (c *changeChecker) record(change *Change) {
	prints := make([]uint64, len(change.Objects))
	for i, o := range change.Objects {
		if o.Image != nil {
			prints[i] = fingerprint(o.Image)
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if change.Steps != 0 {
		first := change.Clock - change.Steps + 1
		if _, repeated := c.ahead[first]; repeated || first <= c.through {
			c.fail("clock value %d recorded twice", first)
		}
		c.ahead[first] = change.Clock
		for last, ok := c.ahead[c.through+1]; ok; last, ok = c.ahead[c.through+1] {
			delete(c.ahead, c.through+1)
			c.through = last
		}
	}
	for i, o := range change.Objects {
		if o.Image == nil {
			delete(c.objects, o.ID)
			continue
		}
		// Parallel commits to one object deliver in either order.
		if old := c.objects[o.ID].image; old == nil || objectVersion(old) <= objectVersion(o.Image) {
			c.objects[o.ID] = checkedObject{o.Image, prints[i]}
		}
	}
	for _, w := range change.Waifs {
		id := w.Value.WaifIdentity()
		c.waifs[id] = max(c.waifs[id], w.Image.Timestamp())
	}
	for _, row := range change.Tasks {
		if row.Status == TaskRowFinished {
			delete(c.tasks, row.ID)
		} else {
			c.tasks[row.ID] = row.Version
		}
	}
	if change.MaxObject != nil {
		c.max = *change.MaxObject
	}
	if change.Pending != nil {
		c.pending = len(*change.Pending)
	}
}

// checkChanges compares after a commit that shared the store lock. It skips a
// store in use: that one's next exclusive holder compares.
func (s *Store) checkChanges() {
	if s.checker != nil && s.mu.TryLock() {
		s.mu.Unlock()
	}
}

// checkChangesLocked compares under store.mu.Lock, when no commit is between
// its publication and its record.
func (s *Store) checkChangesLocked() {
	c := s.checker
	if c == nil {
		return
	}
	// A row change is recorded under its shard lock, so the shards come first.
	s.tasks.lock(^uint64(0))
	defer s.tasks.unlock(^uint64(0))
	c.mu.Lock()
	defer c.mu.Unlock()
	if clock := s.clock.Load(); c.through != clock || len(c.ahead) != 0 {
		c.fail("clock is %d but values after %d were not all recorded; later records %v", clock, c.through, c.ahead)
	}
	if c.max != s.maxObjectID() {
		c.fail("max_object() is %d, recorded %d", s.maxObjectID(), c.max)
	}
	if c.pending != len(s.pendingFinalizations) {
		c.fail("%d values pending finalization, recorded %d", len(s.pendingFinalizations), c.pending)
	}
	start := time.Now()
	small := len(c.objects) <= smallCheck
	if c.failed || !small && start.Before(c.next) {
		return
	}
	inPart := func(n uint64) bool { return small || n%checkParts == uint64(c.part) }
	live, rows := 0, 0
	compare := func(id types.ObjID, obj *Object) {
		if obj == nil {
			return
		}
		live++
		if !inPart(uint64(id)) {
			return
		}
		switch seen := c.objects[id]; {
		case seen.image != obj:
			c.fail("#%d has an image at %d that was not recorded; recorded one at %d", id, objectVersion(obj), objectVersion(seen.image))
		case seen.print != fingerprint(obj):
			c.fail("the image of #%d at %d was edited after it was recorded", id, objectVersion(obj))
		}
	}
	s.dir.forEach(func(id types.ObjID, slot *objectSlot) bool {
		compare(id, slot.ptr.Load())
		return true
	})
	for slot := range s.anonObjects.all {
		obj := slot.ptr.Load()
		compare(obj.id, obj)
	}
	if live != len(c.objects) {
		c.fail("%d objects, recorded %d", live, len(c.objects))
	}
	for i := range s.waifRegistry {
		if !inPart(uint64(i)) {
			continue
		}
		shard := &s.waifRegistry[i]
		shard.mu.RLock()
		for _, values := range shard.classes {
			for id, weak := range values {
				if value, alive := weak.Value(); alive {
					if ts := value.LatestWaifImage().Timestamp(); ts != c.waifs[id] {
						c.fail("WAIF %v has an image at %d, recorded %d", id, ts, c.waifs[id])
					}
				} else {
					delete(c.waifs, id)
				}
			}
		}
		shard.mu.RUnlock()
	}
	for i := range s.tasks.shards {
		for id, row := range s.tasks.shards[i].rows {
			if row.Version != c.tasks[id] {
				c.fail("task %d has row version %d, recorded %d", id, row.Version, c.tasks[id])
			}
			rows++
		}
	}
	if rows != len(c.tasks) {
		c.fail("%d task rows, recorded %d", rows, len(c.tasks))
	}
	if !small {
		took := time.Since(start)
		c.longest = max(c.longest, took)
		if c.part = (c.part + 1) % checkParts; c.part == 0 {
			appendChangeReport(fmt.Sprintf("compared all %d objects by clock %d, longest pass %v\n", live, c.through, c.longest))
			c.longest = 0
		}
		c.next = time.Now().Add(20 * took)
	}
}

// fingerprint covers every saved field. Values compare by their shared
// representation, so an edit inside one goes unseen.
func fingerprint(obj *Object) uint64 {
	var h maphash.Hash
	h.SetSeed(changeSeed)
	add := func(v any) { maphash.WriteComparable(&h, v) }
	add([...]any{obj.id, obj.flags, obj.recycled, obj.anonymous, obj.owner, obj.name, obj.location, obj.lastMove, obj.propDefsCount, objectVersion(obj)})
	for _, ids := range [][]types.ObjID{obj.parents, obj.children.ids(), obj.contents.ids(), obj.anonymousChildren.ids()} {
		add(len(ids))
		for _, id := range ids {
			add(id)
		}
	}
	for _, name := range obj.propOrder {
		add(name)
	}
	sum := h.Sum64()
	for name, prop := range obj.properties.all() { // unordered
		sum += maphash.Comparable(changeSeed, struct {
			name string
			prop Property
		}{name, prop})
	}
	h.Reset()
	for _, v := range obj.verbList {
		add([...]any{v.id, v.namesString, v.owner, v.perms, v.argSpec, v.codeKey, v.hasProgram, v.version})
	}
	return sum ^ h.Sum64()
}
