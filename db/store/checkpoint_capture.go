package store

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"sync"

	"github.com/MongooseMoo/barn/internal/commitgate"
	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/internal/parallel"
	"github.com/MongooseMoo/barn/types"
)

// CheckpointCapture owns the registered timestamp and copies of unversioned
// state. Its single consumer must Close it after materializing and rewriting
// external roots. The caller captures task state within the runtime barrier.
type CheckpointCapture struct {
	tx        *StoreTxn
	segments  []*dirSegment
	bound     types.ObjID
	count     int
	maxObject types.ObjID
	anonymous map[types.ObjID]*Object
	roots     []types.Value
	pending   []types.Value
	// deferred may hold live values, unlike pending.
	deferred  []types.Value
	closeOnce sync.Once
}

// CaptureCheckpoint performs no numbered-object or property walk. The short
// publication exclusion pairs the registered timestamp with directory bounds
// and immutable anonymous images; writers resume before Materialize.
// deferred are the runtime's candidates for finalization. Those the world or a
// root still reaches at the cut are dropped; the rest are saved as pending.
func (s *Store) CaptureCheckpoint(roots []types.Value, deferred ...types.Value) *CheckpointCapture {
	c := s.captureCheckpoint(roots, nil)
	c.deferred = cloneValues(deferred)
	return c
}

func (s *Store) captureCheckpoint(roots []types.Value, ordinary *anonSerializationPlan) *CheckpointCapture {
	grant, err := s.commitGate.Acquire(context.Background(), commitgate.Exclusive)
	if err != nil {
		panic("checkpoint capture gate: " + err.Error())
	}
	defer grant.Release()
	s.noteExclusiveGrant()
	s.mu.Lock()
	defer s.mu.Unlock()
	tx := &StoreTxn{store: s}
	tx.readTS = tx.pinCurrent(ptrShard(tx))
	c := &CheckpointCapture{
		tx: tx, segments: s.dir.segs(),
		bound: s.highWater(), maxObject: s.maxObjectID(),
		count:     s.dir.len(),
		anonymous: make(map[types.ObjID]*Object),
		roots:     cloneValues(roots), pending: cloneValues(s.pendingFinalizations),
	}
	for slot := range s.anonObjects.all {
		obj := slot.ptr.Load()
		c.anonymous[obj.id] = obj
	}
	s.directoryAnonymous.Range(func(key, _ any) bool {
		id := key.(types.ObjID)
		if obj := s.load(id); obj != nil && obj.anonymous {
			c.anonymous[id] = cloneObjectForReadTxn(obj)
		}
		return true
	})
	if ordinary != nil {
		ordinary.captureWaifs(s, c)
	}
	return c
}

func (c *CheckpointCapture) Close() {
	if c == nil {
		return
	}
	c.closeOnce.Do(func() {
		c.tx.Release()
		c.tx = nil
		c.segments = nil
		c.anonymous = nil
		c.roots = nil
		c.pending = nil
		c.deferred = nil
	})
}

func (c *CheckpointCapture) object(id types.ObjID) *Object {
	if obj, ok := c.anonymous[id]; ok {
		return obj
	}
	if id < 0 || id > c.bound {
		return nil
	}
	if isolationprobe.Fault("checkpoint-live-reads") {
		// Deliberately discard timestamp resolution for the checker negative
		// control. Anonymous objects still use their owned boundary copies.
		c.tx.store.mu.RLock()
		obj := c.tx.store.load(id)
		c.tx.store.mu.RUnlock()
		return obj
	}
	return c.tx.object(id)
}

// image returns the image of the WAIF v at the cut, as a first access there
// would leave it. That access is lazy, so the published image can still hold
// overrides of deleted or replaced class properties. Toast too reconciles
// each WAIF with its class as it saves it (waif.cc write_waif).
func (p *anonSerializationPlan) image(v types.Value) *types.WaifImage {
	id := v.WaifIdentity()
	if image := p.images[id]; image != nil {
		return image
	}
	image := p.publishedImage(v)
	if image == nil || image.InvalidClass() {
		return image
	}
	class := p.object(v.Class())
	if class == nil {
		image = types.InvalidClassWaifImage
	} else {
		layout := p.classes[class.id]
		if layout == nil {
			layout = types.NewWaifLayout(appendWaifDefinitions(nil, class.id, p.object))
			lazySet(&p.classes, class.id, layout)
		}
		image = image.Reconciled(layout, class.hasWaifSlot)
	}
	lazySet(&p.images, id, image)
	return image
}

func (p *anonSerializationPlan) publishedImage(v types.Value) *types.WaifImage {
	id := v.WaifIdentity()
	if image := p.captured[id]; image != nil {
		return image
	}
	if p.sealed {
		panic("checkpoint rewriter received a WAIF absent from its captured roots")
	}
	if p.domain == nil {
		// Ordinary snapshot rewriters also accept additional values.
		return v.LatestWaifImage()
	}
	image, ok := v.WaifImageAt(p.domain, p.readTS)
	if !ok {
		if p.err == nil {
			p.err = fmt.Errorf("WAIF %v has no image at checkpoint timestamp %d", id, p.readTS)
		}
		return nil
	}
	return image
}

// visit uses exactly the image used by rewriting. Separate ownership closures
// share this resolver, so task/pending ownership cannot consult a newer graph.
func (p *anonSerializationPlan) visit(v types.Value, anon map[types.ObjID]struct{}, waifs map[types.WaifIdentity]struct{}, resolve func(types.ObjID) *Object) {
	// Anonymous object graphs are independent of MOO value nesting depth.
	// Expand them iteratively so even a long flat chain uses bounded stack.
	var queue []types.ObjID
	p.visitValue(v, anon, waifs, &queue)
	for index := 0; index < len(queue); index++ {
		if obj := resolve(queue[index]); validLiveObject(obj) && obj.anonymous {
			p.visitValue(obj.lastMove, anon, waifs, &queue)
			for _, prop := range obj.properties.all() {
				p.visitValue(prop.value, anon, waifs, &queue)
			}
		}
	}
}

func (p *anonSerializationPlan) visitValue(v types.Value, anon map[types.ObjID]struct{}, waifs map[types.WaifIdentity]struct{}, queue *[]types.ObjID) {
	if !v.MayHoldFinalizable() {
		return
	}
	switch v.Type() {
	case types.TYPE_OBJ, types.TYPE_ANON:
		if !v.IsAnonymous() {
			return
		}
		id := v.ID()
		if _, seen := anon[id]; seen {
			return
		}
		anon[id] = struct{}{}
		*queue = append(*queue, id)
	case types.TYPE_WAIF:
		id := v.WaifIdentity()
		if _, seen := waifs[id]; seen {
			return
		}
		waifs[id] = struct{}{}
		if image := p.image(v); image != nil {
			image.VisitValues(func(value types.Value) { p.visitValue(value, anon, waifs, queue) })
		}
	case types.TYPE_LIST:
		for _, value := range v.Elements() {
			p.visitValue(value, anon, waifs, queue)
		}
	case types.TYPE_MAP:
		for _, pair := range v.PairsInInsertionOrder() {
			p.visitValue(pair[0], anon, waifs, queue)
			p.visitValue(pair[1], anon, waifs, queue)
		}
	}
}

// Materialize walks immutable numbered history. All supplied external roots
// are eagerly frozen into the returned memo,
// which remains usable after Close. Errors do not silently fall back to live
// WAIF properties; the owner must Close on success and failure.
func (c *CheckpointCapture) Materialize() (Snapshot, SnapshotValueRewriter, error) {
	return c.materialize(false)
}

// MaterializeForSerialization stores property names behind OrderedPropertyNames
// so siblings can share immutable name lists during checkpoint writing.
func (c *CheckpointCapture) MaterializeForSerialization() (Snapshot, SnapshotValueRewriter, error) {
	return c.materialize(true)
}

func (c *CheckpointCapture) materialize(shareNames bool) (Snapshot, SnapshotValueRewriter, error) {
	if c == nil || c.tx == nil {
		return Snapshot{}, SnapshotValueRewriter{}, errors.New("closed checkpoint capture")
	}
	p := newAnonSerializationPlan()
	p.domain, p.readTS = c.tx.store.waifs.domain, c.tx.readTS
	snapshot := c.buildSnapshot(p, shareNames)
	if p.err != nil {
		return Snapshot{}, SnapshotValueRewriter{}, p.err
	}
	p.sealed = true
	p.object = nil // the memo is complete; let go of the source images
	return snapshot, SnapshotValueRewriter{plan: p}, nil
}

func (c *CheckpointCapture) buildSnapshot(p *anonSerializationPlan, shareNames bool) Snapshot {
	propertyNames := make(map[types.ObjID][]string, c.count)
	snapshot := Snapshot{
		MaxObject:  c.maxObject,
		Objects:    make(map[types.ObjID]*SnapshotObject, c.count),
		AllObjects: make([]*SnapshotObject, 0, c.count),
	}
	if shareNames {
		snapshot.serializedNames = propertyNames
		snapshot.nameDigests = make(map[*string][16]byte)
	} else {
		snapshot.PropertyNames = propertyNames
	}
	seen := make(map[types.ObjID]struct{})
	waifs := make(map[types.WaifIdentity]struct{})
	visit := func(v types.Value) { p.visit(v, seen, waifs, c.object) }
	images := make([]*Object, 0, c.count)
	byID := make(map[types.ObjID]*Object, c.count)
	for si, segment := range c.segments {
		if segment == nil {
			continue
		}
		for off := range segment.slots {
			id := types.ObjID((si << dirSegShift) | off)
			if id > c.bound {
				break
			}
			if segment.slots[off].Load() == nil {
				continue
			}
			obj := c.anonymous[id]
			if obj == nil {
				if isolationprobe.Fault("checkpoint-live-reads") {
					obj = c.object(id)
				} else {
					obj = c.tx.readObject(id)
				}
			}
			if obj == nil {
				continue
			}
			images = append(images, obj)
			byID[id] = obj
			if isolationprobe.Enabled {
				isolationprobe.Pause(fmt.Sprintf("checkpoint/object-captured/%d", id))
			}
		}
	}
	parent := func(id types.ObjID) *Object {
		if obj := byID[id]; validLiveObject(obj) {
			return obj
		}
		return nil
	}
	p.object = parent

	// The images do not change, so each is copied on its own.
	copies := make([]*SnapshotObject, len(images))
	mayHoldRefs := make([]bool, len(images))
	parallel.Each(len(images), func() func(int) {
		return func(i int) {
			copies[i] = snapshotObjectValue(images[i])
			mayHoldRefs[i] = mayHoldFinalizable(images[i])
		}
	})
	names := snapshotNamesOf(images, shareNames, parent, propertyNames, snapshot.nameDigests)
	var players []playerEntry
	for i, obj := range images {
		snapshot.Objects[copies[i].ID] = copies[i]
		if obj.recycled {
			continue
		}
		if obj.flags.Has(FlagUser) {
			players = append(players, playerEntry{copies[i].ID, obj.playerSince})
		}
		snapshot.AllObjects = append(snapshot.AllObjects, copies[i])
		if mayHoldRefs[i] && !obj.anonymous {
			visit(obj.lastMove)
			// Shared base slots are clear placeholders without values.
			for _, prop := range obj.properties.stored() {
				visit(prop.value)
			}
		}
	}
	slices.SortFunc(players, comparePlayerOrder)
	for _, player := range players {
		snapshot.Players = append(snapshot.Players, player.id)
	}
	taskAnon := make(map[types.ObjID]struct{})
	taskWaifs := make(map[types.WaifIdentity]struct{})
	for _, value := range c.roots {
		p.visit(value, taskAnon, taskWaifs, c.object)
		visit(value)
	}
	for _, value := range c.pending {
		visit(value)
		if value.Type() == types.TYPE_WAIF {
			if _, owned := taskWaifs[value.WaifIdentity()]; owned {
				continue
			}
		}
		if id, direct := directAnonymousRoot(value); direct {
			if _, owned := taskAnon[id]; owned {
				continue
			}
		}
		snapshot.PendingFinalizations = append(snapshot.PendingFinalizations, value)
	}
	for _, value := range c.deferredRoots(p, seen, waifs) {
		visit(value)
		snapshot.PendingFinalizations = append(snapshot.PendingFinalizations, value)
	}
	ids := make([]types.ObjID, 0, len(seen))
	for id := range seen {
		if obj := c.anonymous[id]; validLiveObject(obj) && obj.anonymous {
			ids = append(ids, id)
		} else {
			p.rewrite[id] = types.ObjNothing
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for i, id := range ids {
		serial := c.maxObject + 1 + types.ObjID(i)
		p.rewrite[id] = serial
		p.order = append(p.order, anonSerialID{identity: id, serialID: serial})
	}
	for _, value := range c.roots {
		p.rewriteValue(value)
	}
	for i, value := range snapshot.PendingFinalizations {
		snapshot.PendingFinalizations[i], _ = p.rewriteValue(value)
	}
	for i, so := range copies {
		if mayHoldRefs[i] {
			p.rewriteSnapshotObject(so)
		}
	}
	for _, serial := range p.order {
		obj := c.anonymous[serial.identity]
		so := snapshotObjectValue(obj)
		so.ID = serial.serialID
		p.rewriteSnapshotObject(so)
		snapshot.AnonymousObjects = append(snapshot.AnonymousObjects, so)
		propertyNames[serial.serialID] = snapshotPropertyNames(obj, names, parent)
	}
	// The rewrite memo owns the complete detached graph. Drop the source images
	// now so file serialization cannot keep unrelated historical edges alive.
	p.captured, p.images = nil, nil
	p.domain = nil
	snapshot.waifs = p.waifRewrite
	return snapshot
}

// deferredRoots returns the deferred values that neither anon nor waifs, the
// world already collected, holds. One that another reaches is left out: as in
// Toast, it becomes garbage when the other is gone.
func (c *CheckpointCapture) deferredRoots(p *anonSerializationPlan, anon map[types.ObjID]struct{}, waifs map[types.WaifIdentity]struct{}) []types.Value {
	type candidate struct {
		value types.Value
		anon  map[types.ObjID]struct{}
		waifs map[types.WaifIdentity]struct{}
	}
	in := func(value types.Value, anon map[types.ObjID]struct{}, waifs map[types.WaifIdentity]struct{}) (held bool) {
		if id, direct := directAnonymousRoot(value); direct {
			_, held = anon[id]
		} else {
			_, held = waifs[value.WaifIdentity()]
		}
		return held
	}
	var dead []candidate
	for _, value := range c.deferred {
		if in(value, anon, waifs) {
			continue
		}
		if id, direct := directAnonymousRoot(value); direct && !validLiveObject(c.anonymous[id]) {
			continue // recycled while it waited
		}
		reached := candidate{value, make(map[types.ObjID]struct{}), make(map[types.WaifIdentity]struct{})}
		p.visit(value, reached.anon, reached.waifs, c.object)
		dead = append(dead, reached)
	}
	// Whatever reaches another reaches all that it does, so it comes first;
	// the members of a cycle tie, and the first queued stands for them.
	slices.SortStableFunc(dead, func(a, b candidate) int {
		return cmp.Compare(len(b.anon)+len(b.waifs), len(a.anon)+len(a.waifs))
	})
	coveredAnon, coveredWaifs := make(map[types.ObjID]struct{}), make(map[types.WaifIdentity]struct{})
	var roots []types.Value
	for _, d := range dead {
		if in(d.value, coveredAnon, coveredWaifs) {
			continue
		}
		roots = append(roots, d.value)
		maps.Copy(coveredAnon, d.anon)
		maps.Copy(coveredWaifs, d.waifs)
	}
	return roots
}
