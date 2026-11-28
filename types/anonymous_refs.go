package types

// CollectAnonymousRefs records anonymous IDs nested in value, including WAIF
// properties. retained selects all retained images instead of current properties.
// Each call has independent cycle detection; callers must exclude concurrent mutation.
func CollectAnonymousRefs(value Value, out map[ObjID]struct{}, retained bool) {
	collectAnonymousRefs(value, out, nil, retained)
}

func collectAnonymousRefs(value Value, out map[ObjID]struct{}, visitedWaifs map[WaifIdentity]struct{}, retained bool) {
	if !value.MayHoldFinalizable() {
		return
	}
	switch value.Type() {
	case TYPE_ANON:
		out[value.ID()] = struct{}{}
	case TYPE_WAIF:
		identity := value.WaifIdentity()
		if _, seen := visitedWaifs[identity]; seen {
			return
		}
		if visitedWaifs == nil {
			visitedWaifs = make(map[WaifIdentity]struct{})
		}
		visitedWaifs[identity] = struct{}{}
		if retained {
			value.VisitRetainedWaifValues(func(property Value) { collectAnonymousRefs(property, out, visitedWaifs, true) })
			return
		}
		for _, name := range value.PropertyNames() {
			if property, ok := value.GetProperty(name); ok {
				collectAnonymousRefs(property, out, visitedWaifs, retained)
			}
		}
	case TYPE_LIST:
		for _, elem := range value.Elements() {
			collectAnonymousRefs(elem, out, visitedWaifs, retained)
		}
	case TYPE_MAP:
		// The result is a set, so storage order serves; Pairs would build
		// and cache the map's lookup tree on a live value.
		m := value.goMap()
		for i := range m.flat {
			collectAnonymousRefs(m.flat[i].key, out, visitedWaifs, retained)
			collectAnonymousRefs(m.flat[i].val, out, visitedWaifs, retained)
		}
		collectMapIndexAnonymousRefs(m.index, out, visitedWaifs, retained)
	}
}

func collectMapIndexAnonymousRefs(n *mapIndex, out map[ObjID]struct{}, visitedWaifs map[WaifIdentity]struct{}, retained bool) {
	if n == nil {
		return
	}
	for i := range n.entries {
		collectAnonymousRefs(n.entries[i].entry.key, out, visitedWaifs, retained)
		collectAnonymousRefs(n.entries[i].entry.val, out, visitedWaifs, retained)
	}
	if n.children != nil {
		for _, child := range n.children {
			collectMapIndexAnonymousRefs(child, out, visitedWaifs, retained)
		}
	}
}
