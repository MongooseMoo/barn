package types

func (v Value) visitMapFinalizablePairsInOrder(visit func(key, value Value)) {
	if !v.visitMapFinalizablePairs(visit) {
		v.VisitMapPairs(func(key, value Value) bool {
			visit(key, value)
			return true
		})
	}
}

// visitMapFinalizablePairs visits only the finalizable sides of map pairs, in
// tree order when every pair contributes the same reference sequence.
// Otherwise the caller uses its existing tree-based walk. Exceptional keys
// can change which pairs the tree contains, even when their values are plain.
func (v Value) visitMapFinalizablePairs(visit func(key, value Value)) bool {
	var first mapEntry
	count := 0
	if !v.visitStoredMapPairs(func(entry mapEntry) bool {
		if !mapKeyHasTreeOrder(entry.key) {
			return false
		}
		projected := finalizableSides(entry)
		if projected == (mapEntry{key: None, val: None}) {
			return true
		}
		if count == 0 {
			first = projected
		} else if projected != first {
			return false
		}
		count++
		return true
	}) {
		return false
	}
	for range count {
		visit(first.key, first.val)
	}
	return true
}

func mapKeyHasTreeOrder(key Value) bool {
	if key.tag < 0 || !IsValidMapKey(key) {
		return false
	}
	switch key.Type() {
	case TYPE_FLOAT:
		return !key.IsNaN()
	case TYPE_ERR:
		return key.n <= uint64(E_INTRPT)
	default:
		return true
	}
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

func (v Value) visitStoredMapPairs(visit func(mapEntry) bool) bool {
	if v.n == 0 {
		if index := v.goMap().index; index != nil {
			return visitMapIndexEntries(index, visit)
		}
	}
	for _, entry := range v.flatEntries() {
		if !visit(entry.mapEntry) {
			return false
		}
	}
	return true
}

func visitMapIndexEntries(index *mapIndex, visit func(mapEntry) bool) bool {
	if index == nil {
		return true
	}
	for i := range index.entries {
		if !visit(index.entries[i].entry.mapEntry) {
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
