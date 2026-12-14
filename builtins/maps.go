package builtins

import (
	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/types"
)

// ============================================================================
// LAYER 7.5: MAP BUILTINS
// ============================================================================

// builtinMapkeys returns a list of all keys in the map in tree order.
// mapkeys(map) -> list
// Toast walks the rbtree (mapforeach) with NO separate sort; Keys() is that
// traversal, so re-sorting here would diverge (CompareMapKeys ranks err/float
// and bool/str opposite Toast's runtime type ordinals).
func builtinMapkeys(ctx *Execution, args []types.Value) types.Result {
	return types.Ok(types.NewList(args[0].Keys()))
}

// builtinMapvalues returns a list of all values in the map, sorted by key order
// mapvalues(map) -> list
func builtinMapvalues(ctx *Execution, args []types.Value) types.Result {
	m := args[0]

	// mapvalues(map, key1, key2, ...) -> list of selected values in arg order.
	// Lookup is case-sensitive for string keys in this multi-key form.
	if len(args) > 1 {
		values := make([]types.Value, 0, len(args)-1)
		for i := 1; i < len(args); i++ {
			key := args[i]
			val, found := m.GetWithCase(key, true)
			if !found {
				return types.Err(types.E_RANGE)
			}
			values = append(values, val)
		}
		return types.Ok(types.NewList(values))
	}

	// Values in tree order, matching mapkeys.
	return types.Ok(types.NewList(m.MapValues()))
}

// builtinMapdelete returns a new map with the key removed
// mapdelete(map, key) -> map
func builtinMapdelete(ctx *Execution, args []types.Value) types.Result {
	m := args[0]
	keyOrList := args[1]
	var result types.Value

	// mapdelete(map, {k1, k2, ...}) deletes multiple keys.
	if keyOrList.Type() == types.TYPE_LIST {
		keys := keyOrList.Elements()
		updated, failed, code := m.MapDeleteKeys(keys)
		if code == types.E_RANGE {
			key := keys[failed]
			return types.Result{
				Flow:  types.FlowException,
				Error: types.E_RANGE,
				Val: types.NewList([]types.Value{
					types.NewErr(types.E_RANGE),
					types.NewStr("Key " + PublicLiteral(key) + " not found in map"),
					key,
				}),
			}
		}
		if code != types.E_NONE {
			return types.Err(code)
		}
		result = updated
	} else {
		// Toast's TYPE_NONE (^ or $ on an empty map) is no map's key: E_RANGE.
		if keyOrList.IsUnbound() {
			return types.Err(types.E_RANGE)
		}
		if !types.IsValidMapKey(keyOrList) {
			return types.Err(types.E_TYPE)
		}
		updated, found := m.MapDeleteIfPresent(keyOrList)
		if !found {
			return types.Err(types.E_RANGE)
		}
		result = updated
	}

	// Check the map limit, independently of the list value byte limit.
	if ctx.Session.CheckMapLimitForTask(ctx.Context, result) != types.E_NONE {
		return ctx.spaceResult()
	}

	return types.Ok(result)
}

// builtinMaphaskey tests if a key exists in the map
// maphaskey(map, key) -> int (1 if found, 0 if not)
func builtinMaphaskey(ctx *Execution, args []types.Value) types.Result {
	m := args[0]

	key := args[1]

	// Lists and maps are E_TYPE; anonymous objects and waifs are valid keys.
	// Toast's TYPE_NONE (^ or $ on an empty map) is no map's key.
	if !key.IsUnbound() && !types.IsValidMapKey(key) {
		return types.Err(types.E_TYPE)
	}

	caseSensitive := false
	if len(args) == 3 {
		var ok bool
		if caseSensitive, ok = flagArg(args[2]); !ok {
			return types.Err(types.E_TYPE)
		}
	}

	if key.IsUnbound() {
		return types.Ok(types.NewInt(0))
	}
	_, found := m.GetWithCase(key, caseSensitive)
	if found {
		return types.Ok(types.NewInt(1))
	}
	return types.Ok(types.NewInt(0))
}

// builtinMapmerge merges two maps (map2 values override map1 on duplicates)
// mapmerge(map1, map2) -> map
func builtinMapmerge(ctx *Execution, args []types.Value) types.Result {
	if args[0].Type() != types.TYPE_MAP || args[1].Type() != types.TYPE_MAP {
		return types.Err(types.E_TYPE)
	}
	m1 := args[0]
	m2 := args[1]

	// Start with a copy of map1
	result := m1

	// Add all entries from map2 (overriding any duplicates)
	for _, pair := range m2.Pairs() {
		result = result.MapSet(pair[0], pair[1])
	}

	// Check size limit
	if ctx.Session.CheckMapLimitForTask(ctx.Context, result) != types.E_NONE {
		return ctx.spaceResult()
	}

	return types.Ok(result)
}

func mapsDescriptors() []Descriptor {
	return []Descriptor{
		function("mapkeys", Pure, builtinMapkeys, 1, 1, 10),
		function("mapvalues", Pure, builtinMapvalues, 1, -1, 10),
		function("mapdelete", Ambient, builtinMapdelete, 2, 2, 10, -1),
		function("maphaskey", Pure, builtinMaphaskey, 2, 3, 10, -1, argFlag),
		function("mapmerge", Ambient, builtinMapmerge, 2, 2, 10, 10).plainArityError().hidden().withCapability(config.BarnExtensions),
	}
}
