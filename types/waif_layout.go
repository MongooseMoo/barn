package types

import (
	"slices"
	"unsafe"
)

// waifBitmapSlots is how many definitions stock 64-bit Toast tracks in a
// WAIF's three 32-bit bitmap words. Later ones always occupy a Var.
const waifBitmapSlots = 96

// WaifLayout is the ordered list of ":"-prefixed property definitions a class
// gives its WAIFs, its own first and then its ancestors', as in Toast's
// waif_propdefs. It keeps the definitions' own name strings: a definition is
// the same one only while its name is the same string, not an equal one. A
// layout is immutable and shared by the WAIFs reconciled with it.
type WaifLayout struct {
	names    []string
	keys     []string       // canonical property key of each name, without the ":"
	slots    map[string]int // first slot of each key
	overflow []string
}

// NewWaifLayout takes ownership of names, each starting with ":".
func NewWaifLayout(names []string) *WaifLayout {
	l := &WaifLayout{names: names, keys: make([]string, len(names)), slots: make(map[string]int, len(names))}
	for i, name := range names {
		key := FoldASCII(name[1:])
		l.keys[i] = key
		if _, shadowed := l.slots[key]; shadowed {
			continue
		}
		l.slots[key] = i
		if i >= waifBitmapSlots {
			l.overflow = append(l.overflow, key)
		}
	}
	return l
}

// SameDefinition reports whether a and b are the same string, not equal ones.
func SameDefinition(a, b string) bool {
	return len(a) == len(b) && unsafe.StringData(a) == unsafe.StringData(b)
}

// Names returns the definitions, which the caller must not change.
func (l *WaifLayout) Names() []string { return l.names }

// Matches reports whether l lists exactly these definitions, in this order.
func (l *WaifLayout) Matches(names []string) bool {
	return slices.EqualFunc(l.names, names, SameDefinition)
}

// OverflowSlots returns the keys of the slots that occupy space even while
// they are clear.
func (l *WaifLayout) OverflowSlots() []string {
	if l == nil {
		return nil
	}
	return l.overflow
}

// Definition returns the name key was defined under, or "".
func (l *WaifLayout) Definition(key string) string {
	if l != nil {
		if i, ok := l.slots[key]; ok {
			return l.names[i]
		}
	}
	return ""
}

// VisitDropped visits the keys whose values a WAIF of layout l loses when it is
// next used after its class has come to have the layout current. This is
// Toast's update_waif_propdefs (waif.cc): it walks both lists once, so a
// definition is lost when it is gone, when it was deleted and added again under
// another string, and also when a definition that used to follow it now
// comes before it, as after deleting and adding it again under the same string.
func (l *WaifLayout) VisitDropped(current *WaifLayout, drop func(key string)) {
	if l == nil || l == current {
		return
	}
	next := 0
	dropTo := func(end int) {
		for ; next < end; next++ {
			if key := l.keys[next]; l.slots[key] == next {
				drop(key)
			}
		}
	}
	for _, name := range current.names {
		if next == len(l.names) {
			return
		}
		for i := next; i < len(l.names); i++ {
			if SameDefinition(l.names[i], name) {
				dropTo(i)
				next++
				break
			}
		}
	}
	dropTo(len(l.names))
}

// Renamed returns l after each definition whose key is in names takes the
// name given there, in its old slot, or goes away if that name is empty.
func (l *WaifLayout) Renamed(names map[string]string) *WaifLayout {
	if l == nil {
		return nil
	}
	renamed := make([]string, 0, len(l.names))
	for i, name := range l.names {
		if to, ok := names[l.keys[i]]; ok {
			name = to
		}
		if name != "" {
			renamed = append(renamed, name)
		}
	}
	return NewWaifLayout(renamed)
}
