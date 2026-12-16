package store

import (
	"unsafe"

	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/internal/slotop"
	"github.com/MongooseMoo/barn/types"
)

// ProjectWaif is called after class resolution and permission checks. Only
// already-held overrides qualify. Defaults keep their class dependencies.
// Reading a second field or the entire WAIF keeps image-wide validation.
func (tx *StoreTxn) ProjectWaif(w types.Value, name string, p *slotop.Plan, a, b types.Value, base bool) (types.Value, bool) {
	if tx == nil || tx.live() || tx.liveMutated {
		return types.None, false
	}
	image := tx.cachedWaifImage(w)
	if image == nil || image.whole || image.invalidClass || image.staged != nil {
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
		image.whole = true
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
	return st.baseline, true
}

// Ignore only the projected value. All other overrides, effective slot
// identities, class existence and the descriptor reads still have to agree.
func (image *waifTxnImage) projectedValue(live *types.WaifImage) (types.Value, bool) {
	st := image.projection
	if st.hasPendingBase || st.pendingReads > 0 || image.invalidClass || live.InvalidClass() || image.base.InvalidClass() {
		return types.None, false
	}
	before, current := image.base.Properties(), live.Properties()
	if len(before) != len(current) {
		return types.None, false
	}
	for name, v := range before {
		other, ok := current[name]
		if !ok || unsafe.StringData(image.base.PropertyName(name)) != unsafe.StringData(live.PropertyName(name)) || name != st.name && !v.Identical(other) {
			return types.None, false
		}
	}
	value := current[st.name]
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
		if live.Timestamp() == image.base.Timestamp() || isolationprobe.Fault("waif-map-key-rebase") {
			continue
		}
		v, ok := image.projectedValue(live)
		if !ok {
			return false
		}
		image.staged[image.projection.name] = v
	}
	return true
}
