package types

// WaifSet is an insertion-ordered set of WAIF values keyed by identity.
//
// Every finalization walk (persistent roots, VM roots, closure expansion)
// needs "have I already recorded this waif?" while it grows a result slice.
// Answering that by scanning the slice is O(n) per probe and turns a walk over
// a database holding thousands of waifs into tens of millions of compares per
// task. The set answers in O(1) and hands back the same first-seen-ordered
// slice the scans produced, so callers' ordering guarantees are unchanged.
type WaifSet struct {
	seen   map[WaifIdentity]struct{}
	Values []Value
	// base, when set, is a read-only set whose members count as present.
	// NewWaifSetOver builds a small overlay on a large shared set (the
	// memoized persistent closure) so a per-task liveness check costs
	// O(additions), not a copy of every persistent waif.
	base *WaifSet
}

// NewWaifSetOver returns an empty set layered over base: Has answers true for
// base's members, Add ignores them, and Values holds only the additions. base
// must not be mutated while the overlay is in use.
func NewWaifSetOver(base *WaifSet) *WaifSet {
	return &WaifSet{seen: make(map[WaifIdentity]struct{}), base: base}
}

// NewWaifSet returns a set pre-populated with the waifs in existing, in order.
// Non-waif values are ignored. The returned set does not alias existing.
func NewWaifSet(existing []Value) *WaifSet {
	s := &WaifSet{seen: make(map[WaifIdentity]struct{}, len(existing))}
	for _, v := range existing {
		s.Add(v)
	}
	return s
}

// Add records v if it is a waif not already present and reports whether it
// was newly added.
func (s *WaifSet) Add(v Value) bool {
	if v.tag != int32(TYPE_WAIF) {
		return false
	}
	id := v.WaifIdentity()
	if _, ok := s.seen[id]; ok {
		return false
	}
	if s.base != nil && s.base.Has(v) {
		return false
	}
	if s.seen == nil {
		s.seen = make(map[WaifIdentity]struct{})
	}
	s.seen[id] = struct{}{}
	s.Values = append(s.Values, v)
	return true
}

// Has reports whether v is a waif already present in the set.
func (s *WaifSet) Has(v Value) bool {
	if s == nil || v.tag != int32(TYPE_WAIF) {
		return false
	}
	if _, ok := s.seen[v.WaifIdentity()]; ok {
		return true
	}
	return s.base != nil && s.base.Has(v)
}

// Len returns the number of distinct waifs recorded.
func (s *WaifSet) Len() int { return len(s.Values) }

// AddReachable records waifs reachable through lists, maps and waif properties.
// Already-present waifs (including the overlay base) are not expanded again.
// retained selects all retained property images instead of current properties.
func (s *WaifSet) AddReachable(v Value, retained bool) {
	s.AddReachableReportingAnonymous(v, retained, nil)
}

// AddReachableReportingAnonymous is AddReachable that also passes the id of
// every anonymous object reference it meets to anon, without following it. A
// waif already present is not expanded again, so its anonymous references are
// reported only on the walk that added it.
func (s *WaifSet) AddReachableReportingAnonymous(v Value, retained bool, anon func(ObjID)) {
	switch v.Type() {
	case TYPE_ANON:
		if anon != nil {
			anon(v.ID())
		}
	case TYPE_WAIF:
		if !s.Add(v) {
			return
		}
		if retained {
			v.VisitRetainedWaifValues(func(prop Value) { s.AddReachableReportingAnonymous(prop, true, anon) })
		} else {
			for _, name := range v.PropertyNames() {
				if prop, ok := v.GetProperty(name); ok {
					s.AddReachableReportingAnonymous(prop, false, anon)
				}
			}
		}
	case TYPE_LIST:
		if !v.MayHoldFinalizable() {
			return
		}
		for _, elem := range v.Elements() {
			s.AddReachableReportingAnonymous(elem, retained, anon)
		}
	case TYPE_MAP:
		if !v.MayHoldFinalizable() {
			return
		}
		v.visitMapFinalizablePairsInOrder(func(key, value Value) {
			s.AddReachableReportingAnonymous(key, retained, anon)
			s.AddReachableReportingAnonymous(value, retained, anon)
		})
	}
}
