package types

import "slices"

// VisitMapFinalizablePairs visits potentially finalizable sides in map order.
// Plain sides may be replaced by None. Returning false stops the walk.
func (v Value) VisitMapFinalizablePairs(visit func(key, value Value) bool) {
	if !v.visitMapFinalizablePairs(nil, visit) {
		v.VisitMapPairs(visit)
	}
}

// Return false only if the caller must use its exceptional-key fallback.
// Even a plain value at such a key can displace another entry in tree order.
func (v Value) visitMapFinalizablePairs(skip func(Value) bool, visit func(key, value Value) bool) bool {
	if !v.MapStorageMatchesTree() {
		return false
	}
	needed := func(pair mapEntry) bool {
		return (pair.key != None && (skip == nil || !skip(pair.key))) ||
			(pair.val != None && (skip == nil || !skip(pair.val)))
	}
	var first mapEntry
	uniform := true
	var small [mapFlatLimit]*mapEntry
	count := 0
	v.visitStoredMapPairs(func(entry *mapEntry) bool {
		projected := finalizableSides(*entry)
		if !needed(projected) {
			return true
		}
		if count == 0 {
			first = projected
		} else if projected != first {
			uniform = false
		}
		if count < len(small) {
			small[count] = entry
		}
		count++
		return true
	})
	if uniform {
		for range count {
			if !visit(first.key, first.val) {
				break
			}
		}
		return true
	}
	// Only distinct reference sequences need ordering. Sort pointers to
	// immutable entries instead of copying both columns or building a tree.
	var refs []*mapEntry
	if count <= len(small) {
		refs = small[:count]
	} else {
		refs = make([]*mapEntry, 0, count)
		v.visitStoredMapPairs(func(entry *mapEntry) bool {
			if needed(finalizableSides(*entry)) {
				refs = append(refs, entry)
			}
			return true
		})
	}
	slices.SortFunc(refs, func(a, b *mapEntry) int { return CompareMapKeys(a.key, b.key) })
	for _, entry := range refs {
		if !visit(entry.key, entry.val) {
			break
		}
	}
	return true
}

func finalizableSides(entry mapEntry) mapEntry {
	if !entry.key.MayHoldFinalizable() {
		entry.key = None
	}
	if !entry.val.MayHoldFinalizable() {
		entry.val = None
	}
	return entry
}

func (v Value) visitStoredMapPairs(visit func(*mapEntry) bool) bool {
	if v.n == 0 {
		if index := v.goMap().index; index != nil {
			return visitMapIndexEntries(index, visit)
		}
	}
	entries := v.flatEntries()
	for i := range entries {
		if !visit(&entries[i].mapEntry) {
			return false
		}
	}
	return true
}

func visitMapIndexEntries(index *mapIndex, visit func(*mapEntry) bool) bool {
	if index == nil {
		return true
	}
	for i := range index.entries {
		if !visit(&index.entries[i].entry.mapEntry) {
			return false
		}
	}
	if index.children != nil {
		for _, child := range index.children {
			if !visitMapIndexEntries(child, visit) {
				return false
			}
		}
	}
	return true
}
