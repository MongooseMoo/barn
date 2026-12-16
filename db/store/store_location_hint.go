package store

import "github.com/MongooseMoo/barn/types"

// QuickLocation gives the scheduler a best-effort locality hint. It may be
// stale, and a busy writer looks like an unknown location. Never use this
// for a MOO read, a permission check or a transaction dependency.
func (s *Store) QuickLocation(id types.ObjID) types.ObjID {
	if s == nil || id < 0 {
		return types.ObjNothing
	}
	shard := s.mu.readShard(uintptr(id))
	if !shard.TryRLock() {
		return types.ObjNothing
	}
	defer shard.RUnlock()
	if obj := s.liveObjectLocked(id); obj != nil {
		return obj.location
	}
	return types.ObjNothing
}
