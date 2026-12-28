package types

import (
	"maps"
	"sync/atomic"
	"unsafe"
	"weak"

	"github.com/MongooseMoo/barn/internal/publication"
)

// WaifDomain identifies one publication clock. Its address, not its contents,
// is the identity; the byte prevents zero-size pointer coalescing.
type WaifDomain struct{ _ byte }

// WaifImage is an immutable property image owned by one publication clock.
type WaifImage struct {
	timestamp    uint64
	structure    uint64
	fields       map[string]uint64
	properties   map[string]Value
	layout       *WaifLayout // the class definitions properties were last reconciled with
	invalidClass bool
	shallowBytes atomic.Int64 // cached ShallowBytes(nil): 0=unset, -1=nested, >0=bytes
}

func (i *WaifImage) Timestamp() uint64 { return i.timestamp }

// StructureVersion identifies the last full replacement, even when a
// subsequent field write has advanced Timestamp again.
func (i *WaifImage) StructureVersion() uint64 { return i.structure }

// SameStructure includes class invalidation, renames and complete replacement.
func (i *WaifImage) SameStructure(other *WaifImage) bool { return i.structure == other.structure }

// FieldVersion also distinguishes absent slots from later insertions.
func (i *WaifImage) FieldVersion(name string) uint64    { return i.fields[name] }
func (i *WaifImage) Property(name string) (Value, bool) { v, ok := i.properties[name]; return v, ok }
func (i *WaifImage) Properties() map[string]Value {
	if i.properties == nil {
		return make(map[string]Value)
	}
	return maps.Clone(i.properties)
}
func (i *WaifImage) VisitValues(visit func(Value)) {
	for _, value := range i.properties {
		visit(value)
	}
}

// VisitProperties visits the image's overrides in no particular order.
func (i *WaifImage) VisitProperties(visit func(name string, value Value)) {
	for name, value := range i.properties {
		visit(name, value)
	}
}

// Detached returns a WAIF of no store holding a copy of the image's overrides.
func (i *WaifImage) Detached(class, owner ObjID, identity WaifIdentity) Value {
	v := newWaifWithIdentity(class, owner, identity)
	v.waifRep().properties = maps.Clone(i.properties)
	return v
}

// VisitFinalizable visits the overrides that may refer to an anonymous object
// or a WAIF.
func (i *WaifImage) VisitFinalizable(visit func(string, Value)) {
	for name, value := range i.properties {
		if value.MayHoldFinalizable() {
			visit(name, value)
		}
	}
}

// VisitReferences visits the overrides that can hold another WAIF, until visit
// returns false.
func (i *WaifImage) VisitReferences(visit func(Value) bool) {
	for _, value := range i.properties {
		if value.MayHoldFinalizable() && !visit(value) {
			return
		}
	}
}

// SameReferences reports whether both images hold the same values wherever
// either one can hold another WAIF.
func (i *WaifImage) SameReferences(other *WaifImage) bool {
	return i == other || waifImageReferencesEqual(i, other)
}

// Reconciled returns the image a WAIF's first access after a class change
// leaves, given the class's layout. hasSlot reports whether the class has a
// slot for an override neither layout lists. The result is i itself when
// nothing is discarded.
func (i *WaifImage) Reconciled(current *WaifLayout, hasSlot func(name string) bool) *WaifImage {
	reconciled := i
	drop := func(name string) {
		if _, held := i.properties[name]; !held {
			return
		}
		if reconciled == i {
			reconciled = &WaifImage{timestamp: i.timestamp, structure: i.structure, fields: i.fields,
				properties: maps.Clone(i.properties), layout: current}
		}
		delete(reconciled.properties, name)
	}
	i.layout.VisitDropped(current, drop)
	for name := range i.properties {
		if i.layout.Definition(name) == "" && current.Definition(name) == "" && !hasSlot(name) {
			drop(name)
		}
	}
	return reconciled
}

// VisitPropertyNames visits overrides without copying their map.
func (i *WaifImage) VisitPropertyNames(visit func(string)) {
	for name := range i.properties {
		visit(name)
	}
}

// InvalidClassWaifImage is the image of any WAIF whose class is gone.
var InvalidClassWaifImage = &WaifImage{invalidClass: true}

// InvalidClass reports whether a WAIF access observed that the class was gone.
func (i *WaifImage) InvalidClass() bool { return i.invalidClass }

// Layout returns the class definitions the image's overrides were last
// reconciled with, or nil when it has not been used with its class yet.
func (i *WaifImage) Layout() *WaifLayout { return i.layout }

// HasProperties reports whether the image holds any override.
func (i *WaifImage) HasProperties() bool { return len(i.properties) != 0 }

// ShallowBytes reports the byte size of this WAIF image when none of its
// stored values can contain another WAIF, including unassigned overflow slots.
// Returns (0, false) if any stored value may hold a finalizable/WAIF value.
func (i *WaifImage) ShallowBytes(overflowSlots []string) (int, bool) {
	if len(overflowSlots) == 0 {
		if cached := i.shallowBytes.Load(); cached != 0 {
			return int(cached), cached > 0
		}
		size, ok := WaifShallowBytes(i.properties, nil)
		if ok {
			i.shallowBytes.Store(int64(size))
		} else {
			i.shallowBytes.Store(-1)
		}
		return size, ok
	}
	return WaifShallowBytes(i.properties, overflowSlots)
}

// WaifShallowBytes reports the byte size of a WAIF property map when none of
// its values can hold a finalizable/WAIF value.
func WaifShallowBytes(properties map[string]Value, overflowSlots []string) (int, bool) {
	size := waifVarOverhead
	for _, v := range properties {
		if v.MayHoldFinalizable() {
			return 0, false
		}
		size += cachedValueBytes(v)
	}
	for _, name := range overflowSlots {
		if _, assigned := properties[name]; !assigned {
			size += cachedValueBytes(None)
		}
	}
	return size, true
}

// FlatBytes reports the byte size of this image without the values that can
// hold another WAIF. Those keep their size while SameReferences holds and the
// WAIFs they reach keep theirs.
func (i *WaifImage) FlatBytes(overflowSlots []string) int {
	return WaifFlatBytes(i.properties, overflowSlots)
}

// WaifFlatBytes is FlatBytes of a WAIF property map.
func WaifFlatBytes(properties map[string]Value, overflowSlots []string) int {
	size := waifVarOverhead
	for _, v := range properties {
		if !v.MayHoldFinalizable() {
			size += cachedValueBytes(v)
		}
	}
	for _, name := range overflowSlots {
		if _, assigned := properties[name]; !assigned {
			size += cachedValueBytes(None)
		}
	}
	return size
}

// visibleImages and currentProperties require the payload lock. While
// preparing a parallel commit, its last image has no public timestamp.
func (w *waifRep) visibleImages() []*WaifImage {
	if w.pending != nil && !w.pending.Visible() {
		return w.images[:len(w.images)-1]
	}
	return w.images
}

func (w *waifRep) currentProperties() map[string]Value {
	if w.pending != nil && w.pending.Visible() {
		return w.images[len(w.images)-1].properties
	}
	return w.properties
}

// LatestWaifClass reports the class for a caller holding a publication barrier.
// Readers of an older snapshot use that snapshot's WAIF image instead.
func (v Value) LatestWaifClass() ObjID {
	w := v.waifRep()
	w.mu.RLock()
	defer w.mu.RUnlock()
	images := w.visibleImages()
	if n := len(images); n != 0 && images[n-1].invalidClass {
		return ObjNothing
	}
	return w.class
}

// LatestWaifImage reads without assigning a publication domain. Published
// images are immutable. A detached constructor can still mutate its map.
func (v Value) LatestWaifImage() *WaifImage {
	w := v.waifRep()
	w.mu.RLock()
	defer w.mu.RUnlock()
	images := w.visibleImages()
	if n := len(images); n != 0 {
		return images[n-1]
	}
	return &WaifImage{properties: maps.Clone(w.properties), layout: w.layout}
}

// WaifImageAt attaches a detached value to a clock and selects its snapshot.
// Detached constructor state predates every publication on that clock.
func (v Value) WaifImageAt(domain *WaifDomain, timestamp uint64) (*WaifImage, bool) {
	w := v.waifRep()
	w.mu.RLock()
	if w.domain != nil {
		image, ok := w.imageAtLocked(domain, timestamp)
		w.mu.RUnlock()
		return image, ok
	}
	w.mu.RUnlock()

	// Another reader may attach the WAIF before we acquire the write lock.
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.domain == nil {
		w.domain = domain
		w.images = []*WaifImage{{properties: maps.Clone(w.properties), layout: w.layout}}
		w.layout = nil
	}
	return w.imageAtLocked(domain, timestamp)
}

// imageAtLocked requires the caller to hold the payload's read or write lock.
func (w *waifRep) imageAtLocked(domain *WaifDomain, timestamp uint64) (*WaifImage, bool) {
	if w.domain != domain {
		return nil, false
	}
	images := w.visibleImages()
	for n := len(images) - 1; n >= 0; n-- {
		if images[n].timestamp <= timestamp {
			return images[n], true
		}
	}
	return nil, false
}

// PublishWaifImage is called under the owning store's publication lock after
// validation. Copying the map prevents a transaction retaining a mutable alias.
func (v Value) PublishWaifImage(domain *WaifDomain, timestamp uint64, properties map[string]Value, layout *WaifLayout, invalidClass bool) {
	v.PublishWaifFields(domain, timestamp, properties, layout, invalidClass, nil)
}

// PublishWaifFields merges a validated set of field writes into the current
// image. A nil write set replaces the whole image and invalidates every field.
func (v Value) PublishWaifFields(domain *WaifDomain, timestamp uint64, properties map[string]Value, layout *WaifLayout, invalidClass bool, writes map[string]bool) {
	v.PrepareWaifFields(domain, timestamp, properties, layout, invalidClass, writes, nil)
}

// PrepareWaifFields installs a replacement hidden until the shared
// record becomes visible. A nil record publishes immediately.
func (v Value) PrepareWaifFields(domain *WaifDomain, timestamp uint64, properties map[string]Value, layout *WaifLayout, invalidClass bool, writes map[string]bool, record *publication.Record) *WaifImage {
	w := v.waifRep()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.domain != domain || len(w.images) == 0 || timestamp <= w.images[len(w.images)-1].timestamp {
		panic("invalid WAIF publication domain or timestamp")
	}
	prev := w.images[len(w.images)-1]
	image := &WaifImage{timestamp: timestamp, structure: timestamp, invalidClass: invalidClass}
	if writes == nil {
		image.properties = maps.Clone(properties)
		image.layout = layout
	} else {
		image.structure = prev.structure
		image.fields = maps.Clone(prev.fields)
		if image.fields == nil {
			image.fields = make(map[string]uint64, len(writes))
		}
		image.properties = prev.Properties()
		// The writer validated its reads of the class, so prev's overrides
		// stand under its layout too.
		if image.layout = layout; layout == nil {
			image.layout = prev.layout
		}
		for name, write := range writes {
			if !write {
				continue
			}
			image.fields[name] = timestamp
			image.properties[name] = properties[name]
		}
	}
	w.images = append(w.images, image)
	w.pending = record
	if record == nil {
		w.finishImage()
	}
	return image
}

// Restamp updates a still invisible image after losing a clock CAS.
// Only the owning publisher may access the image before the CAS.
func (i *WaifImage) Restamp(timestamp uint64, writes map[string]bool) {
	i.timestamp = timestamp
	if writes == nil {
		i.structure = timestamp
		return
	}
	for field, write := range writes {
		if write {
			i.fields[field] = timestamp
		}
	}
}

func (v Value) FinishWaifPublication() {
	w := v.waifRep()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.finishImage()
}

func (w *waifRep) finishImage() {
	image := w.images[len(w.images)-1]
	w.properties = image.properties
	w.pending = nil
	if !waifImageReferencesEqual(w.images[len(w.images)-2], image) {
		waifGraphEpoch.Add(1)
	}
}

// PruneWaifImages retains the newest image at or below the live reader floor
// and all later images. It reports whether historical images remain and, when
// they do, the lowest floor at which another call would drop one.
func (v Value) PruneWaifImages(domain *WaifDomain, floor uint64) (uint64, bool) {
	w := v.waifRep()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.domain != domain {
		panic("foreign WAIF history domain")
	}
	keep := 0
	visible := len(w.visibleImages())
	// Keep the predecessor until finishImage compares the reference sets.
	if w.pending != nil && visible == len(w.images) {
		visible--
	}
	for n := visible - 1; n >= 0; n-- {
		if w.images[n].timestamp <= floor {
			keep = n
			break
		}
	}
	if keep > 0 {
		for _, image := range w.images[:keep] {
			if !waifImageReferencesEqual(image, w.images[keep]) {
				waifGraphEpoch.Add(1)
				break
			}
		}
		w.images = append([]*WaifImage(nil), w.images[keep:]...)
	}
	if visible-keep < 2 {
		return 0, false
	}
	return w.images[1].timestamp, true
}

func waifImageReferencesEqual(a, b *WaifImage) bool {
	for name, value := range a.properties {
		if value.MayHoldFinalizable() && b.properties[name] != value {
			return false
		}
	}
	for name, value := range b.properties {
		if value.MayHoldFinalizable() && a.properties[name] != value {
			return false
		}
	}
	return true
}

// VisitRetainedWaifValues is for semantic garbage collection only. An old
// snapshot can first dereference a WAIF after another task replaces its current
// properties, so every still-readable image contributes liveness. Callbacks run
// without the payload lock and may recursively visit other WAIFs.
func (v Value) VisitRetainedWaifValues(visit func(Value)) {
	v.visitWaifValues(true, visit)
}

// A published image is immutable. For a detached WAIF, snapshot its values
// under the same single read lock and release it before following references.
func (v Value) visitWaifValues(retained bool, visit func(Value)) {
	w := v.waifRep()
	w.mu.RLock()
	visible := w.visibleImages()
	if n := len(visible); n != 0 {
		if !retained || n == 1 {
			current := visible[n-1]
			w.mu.RUnlock()
			current.VisitValues(visit)
			return
		}
		images := append([]*WaifImage(nil), visible...)
		w.mu.RUnlock()
		for _, image := range images {
			image.VisitValues(visit)
		}
		return
	}
	detached := make([]Value, 0, len(w.properties))
	for _, value := range w.properties {
		detached = append(detached, value)
	}
	w.mu.RUnlock()
	for _, value := range detached {
		visit(value)
	}
}

// WeakWaif allows history housekeeping without turning the store into a root.
type WeakWaif struct{ pointer weak.Pointer[waifRep] }

func (v Value) WeakWaif() WeakWaif { return WeakWaif{weak.Make(v.waifRep())} }
func (w WeakWaif) Value() (Value, bool) {
	p := w.pointer.Value()
	if p == nil {
		return Value{}, false
	}
	return Value{tag: int32(TYPE_WAIF), ref: unsafe.Pointer(p), finalization: valueContainsFinalizers}, true
}
