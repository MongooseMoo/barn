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
	if image == nil || image.whole || image.invalidClass || image.staged != nil {
		return types.None, false
	}
	if _, exact := image.fields[name]; exact {
		return types.None, false
	}
	v, ok := image.base.Property(name)
	if !ok || v.MayHoldFinalizable() {
		return types.None, false
	}
	st := image.projection
	if st == nil {
		st = &mapKeyState{name: name, baseline: v}
		image.projection = st
	}
	if st.name != name || st.hasPendingBase && base || st.pending != nil || len(st.ops) >= 8 {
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
		if p.Kind.Writes() {
			st.pending = &op
		} else {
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
	st := image.projection
	if st == nil || st.name != name || st.pendingReads == 0 || !types.SameMapValue(st.baseline, captured) {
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
	if image == nil || image.whole || image.staged != nil || next.MayHoldFinalizable() {
		return types.None, false
	}
	st := image.projection
	if st == nil || st.name != name || next.Type() != st.baseline.Type() {
		return types.None, false
	}
	if p == nil {
		if !st.hasPendingBase || !types.IsValidMapKey(key) || next.Type() != types.TYPE_MAP {
			return types.None, false
		}
		st.pending = &projection{plan: &slotop.Plan{Kind: slotop.AliasSet}, arg: key}
		st.hasPendingBase = false
	} else if st.pending == nil || st.pending.plan != p {
		return types.None, false
	}
	if !st.acceptProjection(st.baseline, next, limit) {
		return types.None, false
	}
	image.stage()
	image.staged[name] = next
	lazySet(&image.fields, name, true)
	return st.baseline, true
}

// fieldsValid checks structural and other field dependencies independently.
// Only this override may be replayed against a changed field version.
func (image *waifTxnImage) projectedValue(live *types.WaifImage) (types.Value, bool) {
	st := image.projection
	if st.hasPendingBase || st.pendingReads > 0 || image.invalidClass || live.InvalidClass() || image.base.InvalidClass() {
		return types.None, false
	}
	value, held := live.Property(st.name)
	if !held || unsafe.StringData(image.base.PropertyName(st.name)) != unsafe.StringData(live.PropertyName(st.name)) {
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
		if image.whole || image.projection == nil || !image.projection.hasDelta || image.staged == nil {
			continue
		}
		live, ok := image.value.WaifImageAt(tx.store.waifs.domain, tx.store.readTimestamp())
		if !ok {
			return false
		}
		name := image.projection.name
		if live.FieldVersion(name) == image.base.FieldVersion(name) || isolationprobe.Fault("waif-map-key-rebase") {
			continue
		}
		v, ok := image.projectedValue(live)
		if !ok {
			return false
		}
		image.staged[name] = v
	}
	return true
}
