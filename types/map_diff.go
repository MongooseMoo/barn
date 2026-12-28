package types

// MapDiff compares two versions of a map: it calls remove for each key only
// prev has, and set for each pair of next that prev has not, with prev's value
// for the key or None. A key whose spelling changed is removed and set. Parts
// the two share are skipped without looking inside.
func MapDiff(prev, next Value, set func(key, old, value Value), remove func(key Value)) {
	p, n := prev.mapDiffForm(), next.mapDiffForm()
	if p.index != nil && n.index != nil {
		diffMapIndex(p.index, n.index, set, remove)
		return
	}
	diffMapEntries(p.entries(), n.entries(), set, remove)
}

// mapDiffForm is a map as one of its two storage forms.
type mapDiffForm struct {
	index *mapIndex
	flat  []flatEntry
}

func (v Value) mapDiffForm() mapDiffForm {
	if v.n == 0 {
		if index := v.goMap().index; index != nil {
			return mapDiffForm{index: index}
		}
	}
	return mapDiffForm{flat: v.flatEntries()}
}

func (f mapDiffForm) entries() []*mapEntry {
	if f.index != nil {
		return mapIndexEntries(nil, f.index)
	}
	entries := make([]*mapEntry, len(f.flat))
	for i := range f.flat {
		entries[i] = &f.flat[i].mapEntry
	}
	return entries
}

func diffMapIndex(prev, next *mapIndex, set func(key, old, value Value), remove func(key Value)) {
	if prev == next {
		return
	}
	if prev != nil && next != nil && prev.children != nil && next.children != nil {
		for i, child := range next.children {
			diffMapIndex(prev.children[i], child, set, remove)
		}
		return
	}
	diffMapEntries(mapIndexEntries(nil, prev), mapIndexEntries(nil, next), set, remove)
}

func diffMapEntries(prev, next []*mapEntry, set func(key, old, value Value), remove func(key Value)) {
	// Two versions of a map mostly keep their pairs in one order. Only pairs
	// that do not line up are looked up.
	var at map[mapHash][]int
	matched := make([]bool, len(prev))
	find := func(i int, e *mapEntry) int {
		if i < len(prev) && !matched[i] && prev[i].key.Identical(e.key) {
			return i
		}
		if at == nil {
			at = make(map[mapHash][]int, len(prev))
			for j, o := range prev {
				h := keyHash(o.key)
				at[h] = append(at[h], j)
			}
		}
		for _, j := range at[keyHash(e.key)] {
			if !matched[j] && prev[j].key.Identical(e.key) {
				return j
			}
		}
		return -1
	}
	for i, e := range next {
		old := None
		if j := find(i, e); j >= 0 {
			matched[j] = true
			if old = prev[j].val; old.Identical(e.val) {
				continue
			}
		}
		set(e.key, old, e.val)
	}
	for j, o := range prev {
		if !matched[j] {
			remove(o.key)
		}
	}
}

func mapIndexEntries(entries []*mapEntry, n *mapIndex) []*mapEntry {
	if n == nil {
		return entries
	}
	for i := range n.entries {
		entries = append(entries, &n.entries[i].entry.mapEntry)
	}
	if n.children != nil {
		for _, child := range n.children {
			entries = mapIndexEntries(entries, child)
		}
	}
	return entries
}
