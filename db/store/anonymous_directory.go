package store

import (
	"sync"

	"github.com/MongooseMoo/barn/types"
)

// Anonymous identities are sparse, never reused and too large for objectDir.
// Membership changes take one shard. Updates replace a slot's immutable image
// under the same publication locks as numbered objects.
type anonymousDirectory [rwLockShardCount]struct {
	mu    sync.RWMutex
	slots map[types.ObjID]*objectSlot
}

func (d *anonymousDirectory) slot(id types.ObjID) *objectSlot {
	if id < AnonymousIdentityBase {
		return nil
	}
	sh := &d[uintptr(id)%uintptr(len(d))]
	sh.mu.RLock()
	slot := sh.slots[id]
	sh.mu.RUnlock()
	return slot
}

func (d *anonymousDirectory) load(id types.ObjID) *Object {
	if slot := d.slot(id); slot != nil {
		return slot.ptr.Load()
	}
	return nil
}

func (d *anonymousDirectory) insert(obj *Object) {
	slot := new(objectSlot)
	slot.ptr.Store(obj)
	sh := &d[uintptr(obj.id)%uintptr(len(d))]
	sh.mu.Lock()
	lazySet(&sh.slots, obj.id, slot)
	sh.mu.Unlock()
}

func (d *anonymousDirectory) remove(id types.ObjID) {
	sh := &d[uintptr(id)%uintptr(len(d))]
	sh.mu.Lock()
	delete(sh.slots, id)
	sh.mu.Unlock()
}

// Callers hold store.mu. A scan under a read lock must not reenter the
// directory while yielding. Exclusive store operations can replace images.
func (d *anonymousDirectory) all(yield func(*objectSlot) bool) {
	for i := range d {
		sh := &d[i]
		sh.mu.RLock()
		for _, slot := range sh.slots {
			if !yield(slot) {
				sh.mu.RUnlock()
				return
			}
		}
		sh.mu.RUnlock()
	}
}
