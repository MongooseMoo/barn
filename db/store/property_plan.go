package store

import (
	"math"

	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/internal/slotop"
	"github.com/MongooseMoo/barn/types"
)

// One projected read or discarded-result update. Operations on a slot are
// replayed in program order, so a predicate after a delta sees that delta.
type projection struct {
	plan        *slotop.Plan
	arg, second types.Value
	value       types.Value
	present     bool
	noOp        bool
	limit       int
}

func (op projection) predicate(v types.Value) (bool, bool) {
	switch op.plan.Kind {
	case slotop.Truth:
		return v.Truthy(), true
	case slotop.Type:
		return true, true // validation refuses any value of another type
	case slotop.Compare:
		if v.Type() == types.TYPE_INT && op.arg.Type() == types.TYPE_INT {
			return op.plan.Compare.Test(v.Int(), op.arg.Int()), true
		}
	case slotop.Length:
		if v.Type() == types.TYPE_STR && op.arg.Type() == types.TYPE_INT {
			return op.plan.Compare.Test(int64(v.StrCharLen()), op.arg.Int()), true
		}
		if (v.Type() == types.TYPE_LIST || v.Type() == types.TYPE_MAP) && op.arg.Type() == types.TYPE_INT {
			return op.plan.Compare.Test(int64(v.Len()), op.arg.Int()), true
		}
	case slotop.Member:
		if v.Type() == types.TYPE_LIST && v.Len() <= 256 {
			return v.SetIndex(op.arg) != 0, true
		}
	}
	return false, false
}

// leaf finds v[arg][second]. A read of it raises E_RANGE whether the entry or
// the whole inner map is missing, so to a read those are one answer.
func (op projection) leaf(v types.Value) (types.Value, bool, bool) {
	if v.Type() != types.TYPE_MAP {
		return types.None, false, false
	}
	inner, exists := v.MapGet(op.arg)
	if !exists {
		return types.None, false, op.plan.Kind == slotop.NestedRead
	}
	if inner.Type() != types.TYPE_MAP {
		return types.None, false, false
	}
	val, present := inner.MapGet(op.second)
	return val, present, true
}

func (op *projection) capture(v types.Value) bool {
	switch op.plan.Kind {
	case slotop.NestedRead, slotop.NestedSet:
		var ok bool
		op.value, op.present, ok = op.leaf(v)
		return ok
	case slotop.Delete, slotop.AliasSet:
		return v.Type() == types.TYPE_MAP
	case slotop.Add, slotop.Subtract:
		_, ok := op.sum(v)
		return ok
	case slotop.Append, slotop.SetAdd, slotop.SetRemove:
		return v.Type() == types.TYPE_LIST
	case slotop.Trim:
		return op.trims(v)
	default:
		var ok bool
		op.present, ok = op.predicate(v)
		return ok
	}
}

// maxProjectionOps caps the replay queue per slot before falling back to a
// whole-property read. A single notify() or add_data() emits three ops
// (Append, Length, Trim), so 8 degraded on the third line in one transaction.
const maxProjectionOps = 64

// ProjectProperty only narrows values reached directly on numbered objects.
// A write hint remains pending until the actual MOO setter consumes it.
// Unwinds, quota errors, calls and boundaries may prevent consumption. A pending
// hint always requires the exact original version at validation.
func (tx *StoreTxn) ProjectProperty(id types.ObjID, name string, p *slotop.Plan, arg, second types.Value) (PropertyView, bool) {
	if tx == nil || tx.direct || tx.store == nil || tx.liveMutated {
		return PropertyView{}, false
	}
	if p.Escapes && !isolationprobe.Fault("map-alias-escape") {
		return PropertyView{}, false
	}
	if p.Kind == slotop.Discard {
		if entry := tx.accessRecord(propResolveKey{objID: id, name: name, kind: resolveDiscard}); entry != nil {
			return entry.prop.View(entry.key), entry.ec == types.E_NONE
		}
	}
	obj := tx.object(id)
	if !validLiveObject(obj) || obj.anonymous {
		return PropertyView{}, false
	}
	if p.Kind == slotop.Discard {
		prop, key, ec := tx.resolveDiscardedProperty(id, obj, name)
		return prop.View(key), ec == types.E_NONE
	}
	key, prop, ok := obj.properties.find(name)
	if !ok || prop.clear {
		return PropertyView{}, false
	}
	rk := propertyReadKey{objID: id, name: key}
	if _, whole := tx.propertyReads.get(rk); whole {
		return PropertyView{}, false
	}
	if s := tx.staged; s != nil {
		if _, defined := s.propertyDefines[propertyWriteKey(rk)]; defined || s.createdObjects[id] != nil {
			return PropertyView{}, false
		}
	}
	st := tx.mapKeys[rk]
	if st != nil && (st.pending != nil && p.Kind.Writes() || st.hasPendingBase || len(st.ops) >= maxProjectionOps) {
		return PropertyView{}, false
	}
	if _, staged := tx.propertyWrites[propertyWriteKey(rk)]; staged && (st == nil || !st.hasDelta) {
		if st == nil || p.Kind != slotop.Delete || !st.promoteKeys(prop.value) {
			return PropertyView{}, false
		}
	}
	if p.Kind == slotop.Presence || p.Kind == slotop.AliasRead {
		if prop.value.Type() != types.TYPE_MAP {
			return PropertyView{}, false
		}
		st = tx.mapKeyStateFor(id, key, prop)
		if p.Kind == slotop.Presence {
			st.observePresence(prop.value, arg, second.Truthy())
		} else {
			st.observe(prop.value, arg)
		}
		return prop.View(key), true
	}
	op := projection{plan: p, arg: arg, second: second}
	if !op.capture(prop.value) {
		return PropertyView{}, false
	}
	st = tx.mapKeyStateFor(id, key, prop)
	if p.Guarded {
		st.observe(prop.value, arg)
		if _, present := prop.value.MapGet(arg); present {
			return prop.View(key), true
		}
	}
	if p.Kind.Writes() {
		st.pending = &op
	} else if !st.asked(op) {
		st.queue(op)
	}
	return prop.View(key), true
}

// asked reports whether op repeats a question already queued since the last
// update of the slot, as a flag tested in a loop does.
func (st *mapKeyState) asked(op projection) bool {
	for i := len(st.ops) - 1; i >= 0 && !st.ops[i].plan.Kind.Writes(); i-- {
		if q := &st.ops[i]; q.plan.Kind == op.plan.Kind && q.plan.Compare == op.plan.Compare && q.arg.Identical(op.arg) && q.second.Identical(op.second) {
			return true
		}
	}
	return false
}

func (tx *StoreTxn) WriteProjected(id types.ObjID, name string, p *slotop.Plan, value types.Value, limit int, check func(PropertyView) error) (types.Value, bool, error) {
	if tx == nil || len(tx.mapKeys) == 0 {
		return types.None, false, nil
	}
	rk := propertyReadKey{objID: id, name: propertyNameKey(name)}
	st := tx.mapKeys[rk]
	if st == nil || st.pending == nil || st.pending.plan != p {
		return types.None, false, nil
	}
	if _, whole := tx.propertyReads.get(rk); whole {
		return types.None, false, nil
	}
	obj := tx.object(id)
	if !validLiveObject(obj) {
		return types.None, false, nil
	}
	_, prop, ok := obj.properties.find(name)
	if !ok || prop.clear || prop.value.Type() != value.Type() {
		return types.None, false, nil
	}
	if err := check(prop.View(rk.name)); err != nil {
		return types.None, true, err
	}
	if !st.acceptProjection(prop.value, value, limit, tx.ValueBytesWithin) {
		return types.None, false, nil
	}
	tx.clearLastPropWrite()
	_, pw := tx.writeLocalSlot(id, obj, rk.name, prop, value)
	if pw == nil && tx.propertyWrites[propertyWriteKey(rk)] == nil {
		// An elided set operation must still be a no-op at its place in
		// the replay. Net cancellation of entry edits depends on those
		// entries only; any other net cancellation stays exact.
		if (p.Kind == slotop.SetAdd || p.Kind == slotop.SetRemove) && prop.value.Identical(value) {
			st.ops[len(st.ops)-1].noOp = true
		} else if !st.cancelEntryEdits() {
			tx.degradeMapKey(rk, st, DegradeProjection)
		}
	}
	return prop.value, true, nil
}

func (st *mapKeyState) acceptProjection(before, value types.Value, limit int, within sizeCheck) bool {
	op := *st.pending
	var ok bool
	op.limit = limit
	switch op.plan.Kind {
	case slotop.Append:
		if value.Len() < before.Len() {
			return false
		}
		op.value = value.Slice(before.Len()+1, value.Len())
	case slotop.AliasSet:
		op.value, ok = value.MapGet(op.arg)
		if !ok {
			return false
		}
		st.observe(before, op.arg)
	case slotop.NestedSet:
		op.value, ok, _ = op.leaf(value)
		if !ok {
			return false
		}
	}
	// In non-debug MOO a failed expression can flow into a setter as
	// an error value. Accept only a result the operation actually produced.
	if expected, valid := op.apply(before, within); !valid || !expected.Identical(value) {
		return false
	}
	st.pending = nil
	st.queue(op)
	st.hasDelta = true
	return true
}

// queue adds op to the replay and folds a repeated append, length test and
// trim into the one before it, so a task that prints many lines keeps a short
// replay. A folded replay refuses every value the full one refuses and gives
// the same result otherwise:
//
//   - Appends only lengthen a list, so when it is not over K after the last of
//     them it was not after an earlier one, and it was no larger either.
//   - A trim to K leaves exactly K elements. What a length test says after
//     further appends is then fixed, and one trim at the end keeps the same
//     last K. The list the folded append builds is larger than any the task
//     built, which can only refuse a value near the size limit.
func (st *mapKeyState) queue(op projection) {
	st.ops = append(st.ops, op)
	n := len(st.ops)
	switch op.plan.Kind {
	case slotop.Length:
		if n < 4 || op.present || op.plan.Compare != slotop.GT && op.plan.Compare != slotop.GE {
			return
		}
		first, test, second := &st.ops[n-4], &st.ops[n-3], &st.ops[n-2]
		if second.plan.Kind == slotop.Append && test.plan.Kind == slotop.Length && test.plan.Compare == op.plan.Compare &&
			!test.present && test.arg.Identical(op.arg) && first.extend(second) {
			st.drop(n-2, n)
		}
	case slotop.Trim:
		tail := n - 2
		for tail >= 0 && st.ops[tail].plan.Kind == slotop.Length {
			tail--
		}
		if tail < 1 || st.ops[tail].plan.Kind != slotop.Append || !st.ops[tail-1].trimsTo(op) {
			return
		}
		st.drop(tail+1, n-1)
		if tail >= 3 && st.ops[tail-3].trimsTo(op) && st.ops[tail-2].extend(&st.ops[tail]) {
			st.drop(tail, tail+2)
		}
	}
}

func (op *projection) trimsTo(next projection) bool {
	return op.plan.Kind == slotop.Trim && op.arg.Identical(next.arg) && op.limit == next.limit
}

// extend makes op, an append, also append what next appends.
func (op *projection) extend(next *projection) bool {
	if op.plan.Kind != slotop.Append || op.limit != next.limit {
		return false
	}
	op.value = op.value.Concat(next.value)
	return true
}

// drop removes ops[from:to] and lets go of the values they held.
func (st *mapKeyState) drop(from, to int) {
	n := from + copy(st.ops[from:], st.ops[to:])
	clear(st.ops[n:])
	st.ops = st.ops[:n]
}

// cancelEntryEdits handles entry assignments and deletions whose net result is
// the slot's original map, so that nothing is staged for it. Publishing nothing
// is right while every entry they touched still holds its original value: the
// edits, and the reads inside entries, become reads of those entries. It
// reports false, changing nothing, when another kind of operation is in the
// replay.
func (st *mapKeyState) cancelEntryEdits() bool {
	for _, op := range st.ops {
		switch op.plan.Kind {
		case slotop.AliasSet, slotop.Delete, slotop.NestedSet, slotop.NestedRead:
		default:
			return false
		}
	}
	for _, op := range st.ops {
		if op.plan.Kind == slotop.Delete && op.arg.Type() == types.TYPE_LIST {
			for _, key := range op.arg.Elements() {
				st.observe(st.baseline, key)
			}
			continue
		}
		st.observe(st.baseline, op.arg)
	}
	st.ops, st.hasDelta = nil, false
	return true
}

func (op projection) apply(v types.Value, within sizeCheck) (types.Value, bool) {
	var next types.Value
	switch op.plan.Kind {
	case slotop.Add, slotop.Subtract:
		return op.sum(v)
	case slotop.Append:
		next = v
		for _, e := range op.value.Elements() {
			next = next.Append(e)
		}
	case slotop.SetAdd, slotop.SetRemove:
		next = v
		found := v.SetIndex(op.arg)
		if op.noOp && (op.plan.Kind == slotop.SetAdd) != (found != 0) {
			return types.None, false
		}
		if op.plan.Kind == slotop.SetAdd {
			if found != 0 {
				return v, op.fits(v, within)
			}
			next = v.Append(op.arg)
		} else if found != 0 {
			next = v.DeleteAt(found)
		}
	case slotop.Trim:
		if !op.trims(v) {
			return types.None, false
		}
		next = v.Slice(v.Len()-int(op.arg.Int())+1, v.Len())
	case slotop.Delete:
		var ok bool
		if op.arg.Type() == types.TYPE_LIST {
			var ec types.ErrorCode
			next, _, ec = v.MapDeleteKeys(op.arg.Elements())
			ok = ec == types.E_NONE
		} else {
			next, ok = v.MapDeleteIfPresent(op.arg)
		}
		if !ok {
			return types.None, false
		}
	case slotop.AliasSet:
		next = v.MapSet(op.arg, op.value)
	case slotop.NestedSet:
		inner, ok := v.MapGet(op.arg)
		if !ok || inner.Type() != types.TYPE_MAP {
			return types.None, false
		}
		inner = inner.MapSet(op.second, op.value)
		if !op.fits(inner, within) {
			return types.None, false
		}
		next = v.MapSet(op.arg, inner)
	case slotop.NestedRead:
		val, present, ok := op.leaf(v)
		return v, ok && present == op.present && (!present || val.Identical(op.value))
	default:
		observed, ok := op.predicate(v)
		return v, ok && (observed == op.present || isolationprobe.Fault("predicate-revalidate"))
	}
	return next, op.fits(next, within)
}

// sum adds or subtracts two numbers of one type. Rounding depends on the
// order of the additions, so a replay yields what the task would compute if it
// ran again on v. A result that raises E_FLOAT is refused.
func (op projection) sum(v types.Value) (types.Value, bool) {
	subtract := op.plan.Kind == slotop.Subtract
	switch {
	case v.Type() == types.TYPE_INT && op.arg.Type() == types.TYPE_INT:
		if subtract {
			return types.NewInt(v.Int() - op.arg.Int()), true
		}
		return types.NewInt(v.Int() + op.arg.Int()), true
	case v.Type() == types.TYPE_FLOAT && op.arg.Type() == types.TYPE_FLOAT:
		total := v.Float() + op.arg.Float()
		if subtract {
			total = v.Float() - op.arg.Float()
		}
		if math.IsNaN(total) || math.IsInf(total, 0) {
			return types.None, false
		}
		return types.NewFloat(total), true
	}
	return types.None, false
}

// trims reports whether v[($ - K) + 1..$] is the last K elements of v. A
// longer K raises E_RANGE and a negative one is an empty reversed range.
func (op projection) trims(v types.Value) bool {
	return v.Type() == types.TYPE_LIST && op.arg.Type() == types.TYPE_INT &&
		op.arg.Int() >= 0 && op.arg.Int() <= int64(v.Len())
}

// sizeCheck reports whether a value that can hold WAIFs is at most limit bytes
// in one view of the store. A nil sizeCheck, or one that cannot tell, refuses.
type sizeCheck func(v types.Value, limit int) bool

func (op projection) fits(v types.Value, within sizeCheck) bool {
	switch {
	case op.limit <= 0:
		return true
	case !v.MayHoldFinalizable():
		return types.ValueBytes(v) <= op.limit
	}
	return within != nil && within(v, op.limit)
}

func (st *mapKeyState) replay(v types.Value, within sizeCheck) (types.Value, bool) {
	if st.pending != nil {
		return types.None, false
	}
	for _, op := range st.ops {
		var ok bool
		v, ok = op.apply(v, within)
		if !ok {
			return types.None, false
		}
	}
	return v, true
}

func (tx *StoreTxn) projectionsValid(st *mapKeyState, prop Property) bool {
	if st.version == prop.version {
		return true
	}
	if st.pending == nil && len(st.ops) == 0 {
		return true
	}
	_, ok := st.replay(prop.value, tx.publishedBytesWithin)
	if tx.diag != nil {
		c := &tx.store.conflicts
		c.mu.Lock()
		if ok {
			c.projection.Rescued++
		} else {
			c.projection.Refused++
		}
		c.mu.Unlock()
	}
	return ok
}

func (st *mapKeyState) faultSkipReplay() bool {
	for _, op := range st.ops {
		switch op.plan.Kind {
		case slotop.NestedSet:
			if isolationprobe.Fault("map-nested-rebase") {
				return true
			}
		case slotop.Delete:
			if isolationprobe.Fault("map-key-delete-rebase") {
				return true
			}
		case slotop.Append, slotop.SetAdd, slotop.SetRemove, slotop.Trim:
			if isolationprobe.Fault("list-delta-rebase") {
				return true
			}
		case slotop.Add, slotop.Subtract:
			if isolationprobe.Fault("counter-delta-rebase") {
				return true
			}
		}
	}
	return false
}
