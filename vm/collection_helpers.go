package vm

import (
	"github.com/MongooseMoo/barn/builtins"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// isObjLike reports whether v is an object reference: either a regular object
// (TYPE_OBJ) or an anonymous object (TYPE_ANON). The pre-struct code expressed
// this with a single `v.(types.ObjValue)` assertion, which matched both because
// an anonymous object was an ObjValue carrying an anonymous flag.
func isObjLike(v types.Value) bool {
	return v.Type() == types.TYPE_OBJ || v.Type() == types.TYPE_ANON
}

func setAtIndex(session *builtins.Session, ctx *task.Context, coll types.Value, index types.Value, value types.Value) (types.Value, types.ErrorCode) {
	switch coll.Type() {
	case types.TYPE_LIST:
		if index.Type() != types.TYPE_INT {
			return types.None, types.E_TYPE
		}
		i := int(index.Int())
		if i < 1 || i > coll.Len() {
			return types.None, types.E_RANGE
		}
		result := coll.Set(i, value)
		if err := session.CheckEditLimitForTask(ctx, coll, result, index, value); err != types.E_NONE {
			return types.None, err
		}
		return result, types.E_NONE

	case types.TYPE_STR:
		// Toast (execute.cc OP_INDEXSET) rejects a non-string value with
		// E_TYPE before the range check; only the length check follows it.
		if index.Type() != types.TYPE_INT || value.Type() != types.TYPE_STR {
			return types.None, types.E_TYPE
		}
		i := int(index.Int())
		length := coll.StrCharLen()
		if i < 1 || i > length {
			return types.None, types.E_RANGE
		}
		if value.StrCharLen() != 1 {
			return types.None, types.E_INVARG
		}
		return spliceString(session, ctx, coll, value, length, i-1, i)

	case types.TYPE_MAP:
		// The none that ^ and $ push for an empty map is E_RANGE, before the
		// key type check (execute.cc OP_INDEXSET at Toast origin/master).
		if index.IsUnbound() {
			return types.None, types.E_RANGE
		}
		if !types.IsValidMapKey(index) {
			return types.None, types.E_TYPE
		}
		result := coll.MapSet(index, value)
		if err := session.CheckEditLimitForTask(ctx, coll, result, index, value); err != types.E_NONE {
			return types.None, err
		}
		return result, types.E_NONE

	default:
		return types.None, types.E_TYPE
	}
}

// spliceString accepts character offsets and checks the resulting byte length
// before allocating or reusing the result.
func spliceString(session *builtins.Session, ctx *task.Context, base, replacement types.Value, length, prefix, suffix int) (types.Value, types.ErrorCode) {
	s := base.Str()
	prefixEnd, suffixStart := prefix, suffix
	if len(s) != length {
		prefixEnd = types.CharByteOffset(s, prefix)
		if prefix <= suffix {
			suffixStart = prefixEnd + types.CharByteOffset(s[prefixEnd:], suffix-prefix)
		} else {
			suffixStart = types.CharByteOffset(s, suffix)
		}
	}
	size := prefixEnd + len(replacement.Str()) + len(s) - suffixStart
	if code := session.CheckStringLengthForTask(ctx, size); code != types.E_NONE {
		return types.None, code
	}
	return base.SpliceStr(prefixEnd, suffixStart, length-suffix+prefix, replacement), types.E_NONE
}

// containsWaif reports whether val transitively refers to the target waif,
// used to reject recursive containment (E_RECMOVE) on waif property assignment.
//
// Matches ToastStunt's refers_to (waif.cc:236-268): the leaf "is this the
// target?" test is WAIF INSTANCE IDENTITY — Toast compares the underlying
// `Waif *` pointer (waif.cc:250 `target.v.waif == key.v.waif`), NOT class/owner.
// Under the de-boxed Value, identity is Value.Equal (waifRep-pointer equality,
// F14). Two independently created waifs that happen to share class+owner are
// DISTINCT instances and must not collide.
//
// Like Toast (waif.cc:252-256) it also recurses into the waif's own property
// values, plus nested lists/maps. A visited set keyed on waif identity
// (WaifIdentity, an opaque GC-traced token) guards against cycles formed by waif
// aliasing so traversal always terminates.
func containsWaif(tx *dbstore.StoreTxn, val types.Value, waif types.Value) (bool, types.ErrorCode) {
	if !val.MayHoldFinalizable() {
		return false, types.E_NONE
	}
	var visited map[types.WaifIdentity]struct{}
	return containsWaifVisited(tx, val, waif, &visited)
}

func containsWaifVisited(tx *dbstore.StoreTxn, val types.Value, waif types.Value, visited *map[types.WaifIdentity]struct{}) (bool, types.ErrorCode) {
	if !val.MayHoldFinalizable() {
		return false, types.E_NONE
	}
	switch val.Type() {
	case types.TYPE_WAIF:
		if val.Equal(waif) {
			return true, types.E_NONE
		}
		id := val.WaifIdentity()
		if _, seen := (*visited)[id]; seen {
			return false, types.E_NONE
		}
		if *visited == nil {
			*visited = make(map[types.WaifIdentity]struct{})
		}
		(*visited)[id] = struct{}{}
		var found bool
		var inner types.ErrorCode
		ec := tx.VisitWaifReferences(val, func(held types.Value) bool {
			found, inner = containsWaifVisited(tx, held, waif, visited)
			return !found && inner == types.E_NONE
		})
		if ec == types.E_NONE {
			ec = inner
		}
		return found, ec
	case types.TYPE_LIST:
		for _, element := range val.Elements() {
			if found, ec := containsWaifVisited(tx, element, waif, visited); found || ec != types.E_NONE {
				return found, ec
			}
		}
	case types.TYPE_MAP:
		var found bool
		ec := types.E_NONE
		val.VisitMapFinalizablePairs(func(key, value types.Value) bool {
			found, ec = containsWaifVisited(tx, key, waif, visited)
			if found || ec != types.E_NONE {
				return false
			}
			found, ec = containsWaifVisited(tx, value, waif, visited)
			return !found && ec == types.E_NONE
		})
		return found, ec
	}
	return false, types.E_NONE
}
