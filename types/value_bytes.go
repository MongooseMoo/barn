package types

// Byte-size accounting for MOO values, used to enforce max_list_value_bytes /
// max_map_value_bytes and to implement the value_bytes() builtin. The numbers
// mirror ToastStunt's value_bytes (sizeof(Var) base plus payload).
//
// This lives in the types package (not builtins) so list values can cache their
// own size incrementally: appending to a list is O(1) for size accounting
// instead of re-walking the whole list on every append.

import (
	"maps"
	"math"
	"weak"
)

const (
	// valueVarSize is sizeof(Var) in Toast - the base size for any value.
	valueVarSize = 16
	// listVarOverhead is the fixed overhead of a list value: the list Var plus
	// the length Var (matches Toast's sizeof(Var) + list_sizeof base).
	listVarOverhead = valueVarSize + valueVarSize
	// MapEntryOverhead is the size of a Toast rbnode excluding its key and
	// value Vars, which are counted separately.
	MapEntryOverhead = 24
	waifVarOverhead  = valueVarSize + 56
)

// ValueBytes returns the Toast-equivalent byte size of a value.
func ValueBytes(v Value) int {
	if !v.MayHoldFinalizable() {
		return cachedValueBytes(v)
	}
	return new(ValueSizer).Bytes(v, nil)
}

// cachedValueBytes counts the fixed shape of WAIF-bearing values, excluding
// mutable WAIF slots so shared collection caches cannot retain their sizes.
func cachedValueBytes(v Value) int {
	switch v.Type() {
	case TYPE_INT:
		return valueVarSize
	case TYPE_FLOAT:
		return valueVarSize + 8
	case TYPE_STR:
		return valueVarSize + v.Len() + 1
	case TYPE_OBJ, TYPE_ANON:
		return valueVarSize
	case TYPE_ERR:
		return valueVarSize
	case TYPE_LIST:
		return v.ByteSize()
	case TYPE_MAP:
		return v.mapBytes()
	case TYPE_WAIF:
		return waifVarOverhead
	default:
		return valueVarSize
	}
}

// ValueSizer memoizes sizes of collections containing WAIFs in one read
// view. Keep it with the owner of that view, never on a shared value.
type ValueSizer struct {
	collections map[collectionSizeKey]int
	visiting    map[WaifIdentity]bool
	cyclic      bool
}

// A size cache must not keep an intermediate collection (and everything in
// it) alive after the VM replaces it with the result of an edit.
type collectionSizeKey struct {
	ref weak.Pointer[byte]
	n   uint64
	tag int32
}

// Cyclic reports whether the most recent Bytes call encountered a WAIF cycle.
func (s *ValueSizer) Cyclic() bool { return s.cyclic }

// Bytes counts mutable WAIF slots using the caller's view. A nil reader
// observes detached or committed slots.
func (s *ValueSizer) Bytes(v Value, properties func(Value) map[string]Value) int {
	if !v.MayHoldFinalizable() {
		return cachedValueBytes(v)
	}
	s.cyclic = false
	return s.bytes(v, properties)
}

// ListVarOverhead is the base byte overhead of a list value.
const ListVarOverhead = listVarOverhead

func (s *ValueSizer) bytes(v Value, properties func(Value) map[string]Value) int {
	if !v.MayHoldFinalizable() {
		return cachedValueBytes(v)
	}
	switch v.Type() {
	case TYPE_WAIF:
		id := v.WaifIdentity()
		if s.visiting[id] {
			s.cyclic = true
			return waifVarOverhead
		}
		if s.visiting == nil {
			s.visiting = make(map[WaifIdentity]bool)
		}
		s.visiting[id] = true
		var slots map[string]Value
		if properties != nil {
			slots = properties(v)
		} else {
			w := v.waifRep()
			w.mu.RLock()
			slots = maps.Clone(w.properties)
			w.mu.RUnlock()
		}
		size := waifVarOverhead
		for _, slot := range slots {
			size += s.bytes(slot, properties)
		}
		delete(s.visiting, id)
		return size
	case TYPE_LIST, TYPE_MAP:
		key := collectionSizeKey{weak.Make((*byte)(v.ref)), v.n, v.tag}
		if size := s.collections[key]; size != 0 {
			return size
		}
		size := listVarOverhead
		if v.Type() == TYPE_LIST {
			for _, e := range v.Elements() {
				size += s.bytes(e, properties)
			}
			// Warm the shared structural cache for incremental list edits.
			// The measured total may also include view-dependent WAIF slots.
			v.ByteSize()
		} else {
			v.VisitMapPairs(func(key, value Value) bool {
				size += MapEntryOverhead + s.bytes(key, properties) + s.bytes(value, properties)
				return true
			})
		}
		if !s.cyclic {
			if s.collections == nil {
				s.collections = make(map[collectionSizeKey]int)
			}
			s.collections[key] = size
		}
		return size
	default:
		return cachedValueBytes(v)
	}
}

// RefusedArgListBytes is what ListBytes counts for None. A verb without the d
// flag marks a call's argument list that passed max_list_value_bytes by
// putting None in its first argument's slot (Toast pushes E_QUOTA in place of
// the list and keeps evaluating). The count is above every limit, so the
// call's own check, which runs only for a list of at least the smallest limit,
// always looks at the mark. None is never a MOO value, so nothing else counts
// it.
const RefusedArgListBytes = math.MaxInt32

// sizedTags holds the tags whose ValueBytes is more than valueVarSize. The
// internal tags are negative, so they never index it.
const sizedTags = 1<<TYPE_STR | 1<<TYPE_LIST | 1<<TYPE_MAP | 1<<TYPE_FLOAT | 1<<TYPE_WAIF

// ListBytes is ValueBytes of a list holding elements, without building it. It
// runs on every multi-argument call, so it reads cached collection sizes in
// place and calls ValueBytes only for an uncached one.
func ListBytes(elements []Value) int {
	return ListBytesFor(elements, nil)
}

// ListBytesFor measures prepared argument elements against the caller's view.
// The custom sizer is only needed for elements that may contain a WAIF.
func ListBytesFor(elements []Value, sizeValue func(Value) int) int {
	size := listVarOverhead + valueVarSize*len(elements)
	for i := range elements {
		e := &elements[i]
		// Most arguments are values with no payload: one test skips them.
		if uint(e.tag) < 64 && sizedTags>>uint(e.tag)&1 == 0 {
			continue
		}
		switch TypeCode(e.tag) {
		case tagNone:
			size += RefusedArgListBytes
			continue
		case TYPE_MAP:
			if e.MayHoldFinalizable() {
				break
			}
			size += e.mapBytes() - valueVarSize
			continue
		case TYPE_LIST:
			if !e.MayHoldFinalizable() {
				size += e.ByteSize() - valueVarSize
				continue
			}
		case TYPE_STR:
			size += e.Len() + 1
			continue
		case TYPE_FLOAT, TYPE_WAIF:
		default:
			continue
		}
		if sizeValue != nil && e.MayHoldFinalizable() {
			size += sizeValue(*e) - valueVarSize
		} else {
			size += ValueBytes(*e) - valueVarSize
		}
	}
	return size
}
