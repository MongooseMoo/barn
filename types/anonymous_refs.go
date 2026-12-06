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
		visitPair := func(key, val Value) {
			collectAnonymousRefs(key, out, visitedWaifs, retained)
			collectAnonymousRefs(val, out, visitedWaifs, retained)
		}
		// With no shared WAIF visited set, each key and value expands
		// independently and contributes to the union of anonymous IDs.
		if visitedWaifs == nil && value.visitStoredMapPairs(func(entry mapEntry) bool {
			return mapKeyHasTreeOrder(entry.key)
		}) {
			value.visitStoredMapPairs(func(entry mapEntry) bool {
				visitPair(entry.key, entry.val)
				return true
			})
			return
		}
		if value.visitMapFinalizablePairs(visitPair) {
			return
		}
		// Use the same pairs as the checkpoint writer, including its handling
		// of equivalent keys, without attaching a lookup tree to the live map.
		for _, pair := range value.AppendPairs(nil) {
			visitPair(pair[0], pair[1])
		}
	}
}
