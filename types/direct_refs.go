package types

// VisitDirectFinalizationRefs visits each anonymous or WAIF reference in v,
// descending lists and maps (keys before values), but never object properties.
// Repeated occurrences are reported; the caller owns identity and deduplication.
func (v Value) VisitDirectFinalizationRefs(visit func(Value)) {
	if v.MayHoldFinalizable() {
		v.VisitKnownFinalizableRefs(visit)
	}
}

// VisitKnownFinalizableRefs visits direct references after the caller has
// established MayHoldFinalizable for v. Child collections check their proofs.
func (v Value) VisitKnownFinalizableRefs(visit func(Value)) {
	v.VisitPendingFinalizableRefs(nil, visit)
}

// VisitPendingFinalizableRefs can omit map pairs whose finalizable sides
// are already queued. The caller still deduplicates the references it gets.
func (v Value) VisitPendingFinalizableRefs(queued func(Value) bool, visit func(Value)) {
	switch v.Type() {
	case TYPE_ANON, TYPE_WAIF:
		visit(v)
	case TYPE_LIST:
		for _, elem := range v.Elements() {
			elem.VisitDirectFinalizationRefs(visit)
		}
	case TYPE_MAP:
		pair := func(key, value Value) bool {
			key.VisitDirectFinalizationRefs(visit)
			value.VisitDirectFinalizationRefs(visit)
			return true
		}
		if !v.visitMapFinalizablePairs(queued, pair) {
			v.VisitMapPairs(pair)
		}
	}
}
