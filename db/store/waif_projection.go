package store

import (
	"unsafe"

	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/internal/slotop"
	"github.com/MongooseMoo/barn/types"
)

// ProjectWaif is called after class resolution and permission checks. Only
// already-held overrides qualify. Defaults keep their class dependencies.
// An ordinary read of this field requires its exact version thereafter.
func (tx *StoreTxn) ProjectWaif(w types.Value, name string, p *slotop.Plan, a, b types.Value, base bool) (types.Value, bool) {
	if tx == nil || tx.live() || tx.liveMutated {
		return types.None, false
	}
	image := tx.cachedWaifImage(w)
	if image == nil || image.whole || image.invalidClass {
		return types.None, false
	}
	st := image.projection[name]
	if _, exact := image.fields[name]; exact && st == nil {
		return types.None, false
	}
	v, ok := image.currentProperty(name)
	if !ok || v.MayHoldFinalizable() {
		return types.None, false
	}
	if tx.diag != nil {
		tx.diag.access(waifResource(w, name), false)
	}
	if st == nil {
		st = &mapKeyState{name: name, baseline: v}
		lazySet(&image.projection, name, st)
	}
	if st.hasPendingBase && (base || p != nil && p.Kind.Writes()) || st.pending != nil || len(st.ops) >= maxProjectionOps {
		return types.None, false
	}
	if st.hasDelta && v.Type() == types.TYPE_MAP && st.hasNestedWrite() {
		return types.None, false
	}
	switch {
	case p == nil:
		if v.Type() != types.TYPE_MAP {
			return types.None, false
		}
		if base {
			st.hasPendingBase = true
			st.pendingBase = v
		} else {
			st.pendingReads++
		}
	case p.Escapes:
		return types.None, false
	case p.Kind == slotop.Discard: // the state alone shows it can be read
	case p.Kind == slotop.AliasRead || p.Kind == slotop.Presence:
		if v.Type() != types.TYPE_MAP {
			return types.None, false
		}
		if p.Kind == slotop.AliasRead {
			st.observe(v, a)
		} else {
			st.observePresence(v, a, b.Truthy())
		}
	default:
		op := projection{plan: p, arg: a, second: b}
		if !op.capture(v) {
			return types.None, false
		}
		if p.Guarded {
			st.observe(v, a)
			if _, present := v.MapGet(a); present {
				return v, true
			}
		}
		if p.Kind.Writes() {
			st.pending = &op
		} else if !st.asked(op) {
			st.ops = append(st.ops, op)
		}
	}
	return v, true
}

func (tx *StoreTxn) ObserveWaifKey(w types.Value, name string, captured, key types.Value, presence bool) {
	image := tx.cachedWaifImage(w)
	if image == nil || image.whole {
		return
	}
	st := image.projection[name]
	current, _ := image.currentProperty(name)
	if st == nil || st.pendingReads == 0 || !types.SameMapValue(current, captured) {
		image.observe(name)
		return
	}
	st.pendingReads--
	if presence {
		st.observePresence(captured, key, false)
	} else {
		st.observe(captured, key)
	}
}

// WriteProjectedWaif never admits a new finalizable reference. The VM
// performs its normal containment walk first and merged values must be free
// of such references too, so rebasing cannot introduce a WAIF cycle.
func (tx *StoreTxn) WriteProjectedWaif(w types.Value, name string, p *slotop.Plan, key, next types.Value, limit int) (types.Value, bool) {
	image := tx.cachedWaifImage(w)
	if image == nil || image.whole || next.MayHoldFinalizable() {
		return types.None, false
	}
	st := image.projection[name]
	before, held := image.currentProperty(name)
	if st == nil || !held || next.Type() != st.baseline.Type() {
		return types.None, false
	}
	if p == nil {
		if !st.hasPendingBase || !types.SameMapValue(before, st.pendingBase) || !types.IsValidMapKey(key) || next.Type() != types.TYPE_MAP {
			return types.None, false
		}
		st.pending = &projection{plan: &keyedAssignment, arg: key}
		st.hasPendingBase = false
	} else if st.pending == nil || st.pending.plan != p {
		return types.None, false
	}
	if !st.acceptProjection(before, next, limit) {
		return types.None, false
	}
	image.stage()
	image.staged[name] = next
	if tx.diag != nil {
		tx.diag.access(waifResource(w, name), true)
	}
	lazySet(&image.fields, name, true)
	return before, true
}

// projectedValue checks structural and other field dependencies independently.
// Only this override may be replayed against a changed field version.
func (image *waifTxnImage) projectedValue(live *types.WaifImage, st *mapKeyState) (types.Value, bool) {
	if st.hasPendingBase || st.pendingReads > 0 || image.invalidClass || live.InvalidClass() || image.base.InvalidClass() {
		return types.None, false
	}
	value, held := live.Property(st.name)
	if !held || unsafe.StringData(image.base.Layout().Definition(st.name)) != unsafe.StringData(live.Layout().Definition(st.name)) {
		return types.None, false
	}
	if value.Type() != st.baseline.Type() || value.MayHoldFinalizable() {
		return types.None, false
	}
	if !isolationprobe.Fault("waif-map-key-reads") && !mapEntriesUnchanged(value, st.reads) {
		return types.None, false
	}
	return st.replay(value)
}

func (tx *StoreTxn) rebaseWaifProjectionsLocked() bool {
	for _, image := range tx.waifs {
		if image.whole || len(image.projection) == 0 || image.staged == nil {
			continue
		}
		live, ok := image.value.WaifImageAt(tx.store.waifs.domain, tx.store.readTimestamp())
		if !ok {
			return false
		}
		for name, st := range image.projection {
			if !st.hasDelta || live.FieldVersion(name) == image.base.FieldVersion(name) ||
				isolationprobe.Fault("waif-map-key-rebase") ||
				len(st.ops) > 1 && isolationprobe.Fault("waif-multi-write-rebase") {
				continue
			}
			v, ok := image.projectedValue(live, st)
			if !ok {
				return false
			}
			image.staged[name] = v
		}
	}
	return true
}
