package store

import "github.com/MongooseMoo/barn/types"

// SetPendingFinalizations installs pending finalization values loaded from disk.
func (s *Store) SetPendingFinalizations(values []types.Value) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.pendingFinalizations = cloneValues(values)
}

// TakePendingFinalizations transfers loaded pending values to the runtime's
// startup finalizer. The store queue is cleared atomically so a checkpoint
// cannot write the same root while it is already being processed.
func (s *Store) TakePendingFinalizations() []types.Value {
	s.mu.Lock()
	defer s.mu.Unlock()
	values := cloneValues(s.pendingFinalizations)
	s.pendingFinalizations = nil
	return values
}

// AppendPendingFinalizations records pending finalization values. Direct
// anonymous roots are reduced against the complete graph already queued by
// earlier shutdown tasks: a root already reachable from the queue is redundant,
// while a new root that reaches an older direct root replaces it. Non-root
// values remain distinct because their own finalization semantics must be
// preserved even when they contain an overlapping anonymous reference.
func (s *Store) AppendPendingFinalizations(values []types.Value) {
	if len(values) == 0 {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var waifs *pendingWaifCoverage
	var anonymous map[types.ObjID]struct{}
	for _, value := range values {
		if finalizationValueInList(value, s.pendingFinalizations) {
			continue
		}
		rootID, isDirectRoot := directAnonymousRoot(value)
		if value.Type() == types.TYPE_WAIF {
			if waifs == nil {
				waifs = newPendingWaifCoverage(s.pendingFinalizations)
			}
			if waifs.rootsByIdentity[value.WaifIdentity()] != 0 {
				continue
			}
			closure := waifs.closure(value)
			kept := s.pendingFinalizations[:0]
			for _, existing := range s.pendingFinalizations {
				if closure.Has(existing) {
					waifs.update(existing, -1)
					// The replacement can refer to the same WAIF identity
					// with different anonymous references.
					anonymous = nil
					continue
				}
				kept = append(kept, existing)
			}
			s.pendingFinalizations = kept
			waifs.update(value, 1)
		} else if isDirectRoot {
			if anonymous == nil {
				anonymous = make(map[types.ObjID]struct{})
				s.extendPendingAnonymousCoverageLocked(anonymous, s.pendingFinalizations)
			}
			if _, redundant := anonymous[rootID]; redundant {
				continue
			}
			closure := make(map[types.ObjID]struct{})
			s.expandAnonymousReachabilityLocked(closure, []types.ObjID{rootID}, false)
			if len(closure) > 0 {
				kept := s.pendingFinalizations[:0]
				for _, existing := range s.pendingFinalizations {
					existingRoot, direct := directAnonymousRoot(existing)
					if _, replaced := closure[existingRoot]; direct && replaced {
						continue
					}
					kept = append(kept, existing)
				}
				s.pendingFinalizations = kept
				for id := range closure {
					anonymous[id] = struct{}{}
				}
			}
		}
		if anonymous != nil && !isDirectRoot && value.MayHoldFinalizable() {
			s.extendPendingAnonymousCoverageLocked(anonymous, []types.Value{value})
		}
		s.pendingFinalizations = append(s.pendingFinalizations, value)
	}
}

// pendingFinalizationsForSnapshotLocked resolves the last ownership overlap at
// the checkpoint boundary. A value serialized by a queued or suspended task is
// task-owned and must not also appear in the pending-finalization section.
// Caller holds s.mu for reading or writing.
func (s *Store) pendingFinalizationsForSnapshotLocked(taskRoots []types.Value) []types.Value {
	if len(s.pendingFinalizations) == 0 || len(taskRoots) == 0 {
		return cloneValues(s.pendingFinalizations)
	}

	taskWaifs := types.NewWaifSet(nil)
	anonRefs := make(map[types.ObjID]struct{})
	for _, root := range taskRoots {
		taskWaifs.AddReachable(root, false)
		types.CollectAnonymousRefs(root, anonRefs, false)
	}
	taskAnonymous := make(map[types.ObjID]struct{}, len(anonRefs))
	queue := make([]types.ObjID, 0, len(anonRefs))
	for id := range anonRefs {
		queue = append(queue, id)
	}
	s.expandAnonymousReachabilityLocked(taskAnonymous, queue, false)

	kept := make([]types.Value, 0, len(s.pendingFinalizations))
	for _, value := range s.pendingFinalizations {
		if taskWaifs.Has(value) {
			continue
		}
		if id, direct := directAnonymousRoot(value); direct {
			if _, owned := taskAnonymous[id]; owned {
				continue
			}
		}
		kept = append(kept, value)
	}
	return kept
}

func finalizationValueInList(needle types.Value, values []types.Value) bool {
	for _, candidate := range values {
		if needle.Type() != candidate.Type() {
			continue
		}
		switch needle.Type() {
		case types.TYPE_ANON:
			if needle.ID() == candidate.ID() {
				return true
			}
		case types.TYPE_WAIF:
			if needle.Equal(candidate) {
				return true
			}
		default:
			if needle.Equal(candidate) {
				return true
			}
		}
	}
	return false
}

// pendingWaifCoverage is scoped to one append under the store lock. Each
// queued root contributes its own closure because equal identities can have
// distinct backing values. Value keys distinguish those backing values.
type pendingWaifCoverage struct {
	closures        map[types.Value]*types.WaifSet
	rootsByIdentity map[types.WaifIdentity]int
}

func newPendingWaifCoverage(values []types.Value) *pendingWaifCoverage {
	coverage := &pendingWaifCoverage{
		closures:        make(map[types.Value]*types.WaifSet),
		rootsByIdentity: make(map[types.WaifIdentity]int),
	}
	for _, value := range values {
		if value.Type() == types.TYPE_WAIF {
			coverage.update(value, 1)
		}
	}
	return coverage
}

func (coverage *pendingWaifCoverage) closure(root types.Value) *types.WaifSet {
	if closure := coverage.closures[root]; closure != nil {
		return closure
	}
	closure := types.NewWaifSet(nil)
	closure.AddReachable(root, false)
	coverage.closures[root] = closure
	return closure
}

func (coverage *pendingWaifCoverage) update(root types.Value, delta int) {
	for _, member := range coverage.closure(root).Values {
		id := member.WaifIdentity()
		if count := coverage.rootsByIdentity[id] + delta; count > 0 {
			coverage.rootsByIdentity[id] = count
		} else {
			delete(coverage.rootsByIdentity, id)
		}
	}
}

func directAnonymousRoot(value types.Value) (types.ObjID, bool) {
	if (value.Type() == types.TYPE_OBJ || value.Type() == types.TYPE_ANON) && value.IsAnonymous() {
		return value.ID(), true
	}
	return 0, false
}

// extendPendingAnonymousCoverageLocked adds live anonymous objects reachable
// from the supplied pending values. Caller holds s.mu.
func (s *Store) extendPendingAnonymousCoverageLocked(reachable map[types.ObjID]struct{}, values []types.Value) {
	refs := make(map[types.ObjID]struct{})
	for _, value := range values {
		types.CollectAnonymousRefs(value, refs, false)
	}
	queue := make([]types.ObjID, 0, len(refs))
	for id := range refs {
		queue = append(queue, id)
	}
	s.expandAnonymousReachabilityLocked(reachable, queue, false)
}

func cloneValues(values []types.Value) []types.Value {
	if len(values) == 0 {
		return nil
	}
	return append([]types.Value(nil), values...)
}
