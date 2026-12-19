package store

import (
	"cmp"
	"fmt"
	"hash/maphash"
	"slices"

	"github.com/MongooseMoo/barn/types"
)

// RetryCost is additive. Each attempt actually discarded by the runtime
// appears in exactly one of Sole, Shared or Unattributed.
type RetryCost struct {
	Attempts uint64
	Ticks    int64
}

func (c *RetryCost) add(ticks int64) { c.Attempts++; c.Ticks += ticks }

type Contention struct {
	SQLite                     SQLiteCounts
	Pairs                      []PairCost
	DroppedPairs               uint64
	Sole, Shared, Unattributed RetryCost
	Edges                      []ContentionEdge
	DroppedEdges               uint64
}

// VerbPair uses the defining objects of both root verbs instead of a
// different pair for every player inheriting the verb.
type VerbPair struct {
	Reader, Publisher ConflictLabel
	Known             bool
}

// Involved counts a pair once per retry even when many keys were stale.
// OnlyPair counts retries for which every key implicated this known pair.
type PairCost struct {
	VerbPair
	Involved, OnlyPair RetryCost
}

// SetConflictTask associates samples with the existing task timelines.
func (tx *StoreTxn) SetConflictTask(id int64) {
	if tx != nil && tx.diag != nil {
		tx.diag.taskID = id
	}
}

func (tx *StoreTxn) diagnosticRoot() ConflictLabel {
	root := tx.conflictLabelValue()
	if tx.diag.attempt > 0 {
		root.Obj = tx.diag.definer
	}
	return root
}

func (tx *StoreTxn) diagnosticWriter(version uint64, site ConflictSite) writerEntry {
	return writerEntry{version: version, site: site, label: tx.conflictLabelValue(), point: tx.diag.point, root: tx.diagnosticRoot(), taskID: tx.diag.taskID}
}

// Dependency groups retries by code and resource. WAIFs group by class
// and field so a population of instances doesn't obscure a common path.
type Dependency struct {
	Publisher           ConflictLabel
	Reader              ConflictLabel
	ReadSite            ConflictSite
	Writer              ConflictLabel
	WriteSite           ConflictSite
	WriterKnown         bool
	Kind                string
	Object              types.ObjID
	Name, Field, Reason string
}

// Involved is inclusive (never sum it across edges). Sole is the upper
// bound if removing just this validation dependency were sufficient.
type ContentionEdge struct {
	lastRetry uint64
	Dependency
	ExampleReaderTask, ExampleWriterTask int64
	Involved, Sole                       RetryCost
	ExampleIdentity, ExampleKey          string
	ExampleReadTick, ExampleLossTick     int64
}

type resource struct {
	identity    types.WaifIdentity
	kind        ConflictKind
	obj         types.ObjID
	name, field string
}

type versionedResource struct {
	resource
	version uint64
}

type dependencyDetail struct {
	identity           types.WaifIdentity
	field, reason, key string
	class              types.ObjID
	version            uint64
}

func (image *waifTxnImage) describeConflict(live *types.WaifImage, field, reason string) *dependencyDetail {
	x := &dependencyDetail{field: field, reason: reason, class: image.value.Class(), identity: image.value.WaifIdentity()}
	if live == nil {
		return x
	}
	x.version = live.Timestamp()
	if reason == "structure-changed" {
		x.version = live.StructureVersion()
	}
	if field == "" {
		return x
	}
	x.version = live.FieldVersion(field)
	before, was := image.base.Property(field)
	after, now := live.Property(field)
	switch {
	case was != now:
		x.reason = "membership-changed"
	case reason == "field-version":
		x.reason = "value-changed"
		if !was || before.Identical(after) {
			x.reason = "same-value"
		}
	case reason == "projection-rejected" && now:
		if st := image.projection[field]; st != nil && len(st.reads) > 0 {
			x.reason, x.key = describeMapLoss(st, after)
		}
	}
	return x
}

func (tx *StoreTxn) notePublishedWAIF(image *waifTxnImage, ts uint64) {
	r := waifResource(image.value, "")
	tx.publishedResource(r, ts)
	if !image.whole {
		for name, written := range image.fields {
			if written {
				r.field = name
				tx.publishedResource(r, ts)
			}
		}
	}
}

func (tx *StoreTxn) notePublishedObjects(ws *writeSet, ts uint64) {
	if tx.staged != nil {
		for k := range tx.staged.verbWrites {
			if obj := tx.store.liveObjectLocked(k.objID); validLiveObject(obj) {
				if v := obj.verbByID(k.id); v != nil && v.version == ts && len(v.names) > 0 {
					tx.publishedResource(resource{kind: ConflictVerb, obj: k.objID, name: v.names[0]}, ts)
				}
			}
		}
	}
	for i := range ws.entries {
		img := ws.entries[i].img
		if img == nil {
			continue
		}
		for _, kind := range [...]ConflictKind{ConflictScalar, ConflictRelationship, ConflictParents, ConflictChildren, ConflictPropertyScan, ConflictPropertyShape, ConflictVerbScan} {
			if objectReadVersion(kind, img) == ts {
				tx.publishedResource(resource{kind: kind, obj: img.id}, ts)
			}
		}
	}
}

type resourceSites struct {
	reads  map[resource]readPosition
	writes map[resource]ConflictSite
}

type readPosition struct {
	site  ConflictSite
	ticks int64
}

func (d *txnConflictDiag) access(r resource, write bool) {
	if d.siteFn == nil {
		return
	}
	if write {
		site, _ := d.siteFn()
		lazySet(&d.resources.writes, r, site)
		if r.kind == ConflictWaif && r.field != "" {
			r.field = ""
			lazySet(&d.resources.writes, r, site)
		}
	} else if _, ok := d.resources.reads[r]; !ok {
		site, ticks := d.siteFn()
		lazySet(&d.resources.reads, r, readPosition{site, ticks})
	}
}

func (tx *StoreTxn) resourceAccess(kind ConflictKind, id types.ObjID, name string, write bool) {
	if tx.diag != nil {
		tx.diag.access(resource{kind: kind, obj: id, name: name}, write)
	}
}

func waifResource(value types.Value, field string) resource {
	return resource{kind: ConflictWaif, obj: types.ObjNothing, identity: value.WaifIdentity(), field: field}
}

// Keep only exact, versioned writer evidence. Eviction means unknown.
type contentionState struct {
	pairs   map[VerbPair]*PairCost
	writers map[versionedResource]writerEntry
	order   []versionedResource
	cursor  int
	edges   map[Dependency]*ContentionEdge
	totals  Contention
}

func (tx *StoreTxn) publishedResource(r resource, version uint64) {
	if tx.diag == nil || version == 0 {
		return
	}
	d := tx.diag
	site, ok := d.resources.writes[r]
	if !ok {
		site = ConflictSite{Obj: types.ObjNothing}
	}
	c := &tx.store.conflicts
	c.mu.Lock()
	defer c.mu.Unlock()
	c.contention.recordWriter(r, tx.diagnosticWriter(version, site))
}

func (h *contentionState) recordWriter(r resource, writer writerEntry) {
	k := versionedResource{r, writer.version}
	if _, ok := h.writers[k]; !ok {
		if len(h.order) < maxWriterSlots {
			h.order = append(h.order, k)
		} else {
			delete(h.writers, h.order[h.cursor])
			h.order[h.cursor] = k
			h.cursor = (h.cursor + 1) % len(h.order)
		}
	}
	lazySet(&h.writers, k, writer)
}

// Never retain a map key or expose its literal in a report.
var diagnosticSeed = maphash.MakeSeed()

func describeMapLoss(st *mapKeyState, live types.Value) (string, string) {
	if live.Type() != types.TYPE_MAP {
		return "type-changed", ""
	}
	for i, r := range st.reads {
		if !mapEntriesUnchanged(live, st.reads[i:i+1]) {
			reason := "entry-changed"
			if r.presenceOnly {
				reason = "membership-changed"
			}
			return reason, fmt.Sprintf("%s/%016x", r.key.Type().String(), maphash.String(diagnosticSeed, r.key.String()))
		}
	}
	return "projection-rejected", ""
}

// resourceConflictLocked names the writer and the loser's read site of c, a
// conflict on neither a property nor a map key, from the versioned writers and
// the transaction's resource reads; a WAIF conflict per field. The caller
// holds census.mu.
func (tx *StoreTxn) resourceConflictLocked(c *ReadConflict) (writer writerEntry, known bool, read conflictReadSite, found bool) {
	r := resource{kind: c.Kind, obj: c.ObjID, name: c.Name}
	version := c.Live
	if x := c.diag.detail; x != nil && c.Kind == ConflictWaif {
		r.field = x.field
		r.identity, r.name = x.identity, ""
		version = x.version
	}
	pos, found := tx.diag.resources.reads[r]
	read.site, read.ticks = pos.site, pos.ticks
	if c.Kind == ConflictExternal {
		// The very next write after the first read invalidated the epoch.
		version = c.Read + 1
	}
	writer, known = tx.store.conflicts.contention.writers[versionedResource{r, version}]
	return writer, known, read, found
}

// edgeLocked describes the loss of c for the contention edges, with the writer
// and read site addDiagLocked named.
func (tx *StoreTxn) edgeLocked(c *ReadConflict, writer writerEntry, known bool, read conflictReadSite, found bool, ticks int64) ContentionEdge {
	d := tx.diag
	dep := Dependency{Reader: tx.diagnosticRoot(), Kind: c.Kind.String(), Object: c.ObjID, Name: c.Name, Reason: "version-changed"}
	var identity, key string
	if c.Kind != ConflictProperty && c.Kind != ConflictMapKey {
		if x := c.diag.detail; x != nil && c.Kind == ConflictWaif {
			dep.Object, dep.Field = x.class, x.field
			identity, dep.Name = c.Name, ""
		}
		if c.Kind == ConflictExternal {
			dep.Reason = "external-epoch"
			if h := d.externalHandle[c.Name]; h != 0 {
				dep.Name = fmt.Sprintf("read-handle-%d", h)
			}
			if known {
				if writer.handle != 0 {
					dep.Field = fmt.Sprintf("publisher-handle-%d", writer.handle)
				}
				dep.Reason = "external-" + writer.sqliteKind
				if writer.rowsChanged {
					dep.Reason += "-rows-changed"
				} else {
					dep.Reason += "-no-row-delta"
				}
			}
		}
	}
	if c.Missing {
		dep.Reason = "missing"
	} else if x := c.diag.detail; x != nil {
		dep.Reason, key = x.reason, x.key
	} else if c.diag.compared {
		dep.Reason = "value-changed"
		if c.diag.unchanged {
			dep.Reason = "same-value"
		}
	}
	dep.ReadSite, dep.WriteSite = ConflictSite{Obj: types.ObjNothing}, ConflictSite{Obj: types.ObjNothing}
	readTick := int64(-1)
	if found {
		dep.ReadSite = read.site
		readTick = read.ticks
	}
	if known {
		dep.Publisher = writer.root
		dep.WriterKnown = true
		dep.Writer = writer.label
		dep.WriteSite = writer.site
	}
	return ContentionEdge{Dependency: dep, ExampleReaderTask: d.taskID, ExampleWriterTask: writer.taskID, ExampleIdentity: identity, ExampleKey: key, ExampleReadTick: readTick, ExampleLossTick: ticks}
}

// NoteDiscardedAttempt runs at the same two retry decisions as RetryWaste.
// Validation alone is insufficient: cancellation or a terminal loss is not a retry.
func (tx *StoreTxn) NoteDiscardedAttempt(ticks int64) {
	if tx == nil || tx.store == nil || !tx.store.ConflictCensusTracking() {
		return
	}
	d := tx.diag
	c := &tx.store.conflicts
	c.mu.Lock()
	defer c.mu.Unlock()
	h := &c.contention
	// A transaction already in flight when tracking was enabled has no sites.
	if d == nil {
		h.totals.Unattributed.add(ticks)
		return
	}
	switch d.staleKeys {
	case 0:
		h.totals.Unattributed.add(ticks)
	case 1:
		h.totals.Sole.add(ticks)
	default:
		h.totals.Shared.add(ticks)
	}
	h.totals.DroppedEdges += d.omitted
	pairs := make(map[VerbPair]struct{})
	for i := range d.pending {
		example := &d.pending[i]
		key := example.Dependency
		pairs[VerbPair{Reader: key.Reader, Publisher: key.Publisher, Known: key.WriterKnown}] = struct{}{}
		e := h.edges[key]
		if e == nil {
			if len(h.edges) >= maxConflictPaths {
				h.totals.DroppedEdges++
				continue
			}
			row := *example
			e = &row
			lazySet(&h.edges, key, e)
		}
		// One attempt can hit this class/field on many WAIF instances.
		// The attempt sequence is local to this census and resets with it.
		seq := h.totals.Sole.Attempts + h.totals.Shared.Attempts + h.totals.Unattributed.Attempts
		if e.lastRetry == seq {
			continue
		}
		e.lastRetry = seq
		e.Involved.add(ticks)
		if d.staleKeys == 1 {
			e.Sole.add(ticks)
		}
	}
	for pair := range pairs {
		p := h.pairs[pair]
		if p == nil {
			if len(h.pairs) >= maxConflictPaths {
				h.totals.DroppedPairs++
				continue
			}
			p = &PairCost{VerbPair: pair}
			lazySet(&h.pairs, pair, p)
		}
		p.Involved.add(ticks)
		if len(pairs) == 1 && pair.Known && d.omitted == 0 {
			p.OnlyPair.add(ticks)
		}
	}
	d.pending = nil
	d.omitted = 0
	d.staleKeys = 0
}

func (h *contentionState) snapshot() Contention {
	out := h.totals
	for _, p := range h.pairs {
		out.Pairs = append(out.Pairs, *p)
	}
	out.Edges = make([]ContentionEdge, 0, len(h.edges))
	for _, e := range h.edges {
		out.Edges = append(out.Edges, *e)
	}
	return out
}

func (c *Contention) sort() {
	slices.SortFunc(c.Pairs, func(a, b PairCost) int {
		return cmp.Or(cmp.Compare(b.Involved.Ticks, a.Involved.Ticks), cmp.Compare(b.OnlyPair.Ticks, a.OnlyPair.Ticks),
			cmp.Compare(a.Reader.Verb, b.Reader.Verb), cmp.Compare(a.Reader.Obj, b.Reader.Obj),
			cmp.Compare(a.Publisher.Verb, b.Publisher.Verb), cmp.Compare(a.Publisher.Obj, b.Publisher.Obj))
	})
	slices.SortFunc(c.Edges, func(a, b ContentionEdge) int {
		return cmp.Or(cmp.Compare(b.Involved.Ticks, a.Involved.Ticks), cmp.Compare(b.Sole.Ticks, a.Sole.Ticks),
			cmp.Compare(a.Reader.Verb, b.Reader.Verb), cmp.Compare(a.Reader.Obj, b.Reader.Obj), compareSite(a.ReadSite, b.ReadSite),
			cmp.Compare(a.Writer.Verb, b.Writer.Verb), cmp.Compare(a.Writer.Obj, b.Writer.Obj), compareSite(a.WriteSite, b.WriteSite),
			cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Object, b.Object), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Field, b.Field), cmp.Compare(a.Reason, b.Reason))
	})
}
