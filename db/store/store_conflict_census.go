package store

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/MongooseMoo/barn/types"
)

// What a transaction lost validation on, and a census of it per key.
//
// Validation compares every read a transaction recorded with the live store.
// Each read found stale is kept as a ReadConflict on the transaction
// (StoreTxn.Conflicts) -- all of them, not only the first one met. A commit
// that loses publishes its record to the store's census, which counts per key
// (kind, object, name) how many lost commits were stale on it, and in how many
// it was the only stale key. A renewal refused at a stale hot read (see
// store_hot_read.go) is counted apart, as a refusal: the task keeps the
// transaction it had and has not lost anything yet.
//
// With tracking switched on (SetConflictCensusTracking), a transaction also
// samples the clock at its first read of each property slot. When it later
// loses on that slot, the validator looks up the first rewrite of the slot
// after the version read. If that rewrite was at or before the sampled clock
// the read was stale when it was made: the task was certain to lose from that
// read on, which is the case a read at the current clock would have avoided.
//
// The census is bounded. Past maxConflictKeys keys every further key counts
// into one overflow row, and past maxConflictLabels labels per key every
// further label counts into that key's OtherLabels, so the sums stay exact.

const (
	// maxConflictKeys bounds the keys the census counts separately.
	maxConflictKeys = 65536
	// maxConflictLabels bounds the labels counted separately per key.
	maxConflictLabels = 8
	// maxHotReadKeys bounds the hot property slots whose renewals are counted
	// separately.
	maxHotReadKeys = 1024
)

// HotReadCount is, for one hot property slot, the renewals at a stale read of
// it that were made, refused and declined: the store-wide HotReadStats split
// per slot, counted while tracking is on.
type HotReadCount struct {
	ObjID    types.ObjID
	Name     string
	Renewed  uint64
	Refused  uint64
	Declined uint64
}

// ConflictKind says which kind of read a transaction lost validation on.
type ConflictKind uint8

const (
	// ConflictScalar is an object's name, owner or flags.
	ConflictScalar ConflictKind = iota
	// ConflictRelationship is an object's location, contents, parents or children.
	ConflictRelationship
	// ConflictProperty is one property slot.
	ConflictProperty
	// ConflictPropertyScan is a read of all of an object's property slots.
	ConflictPropertyScan
	// ConflictPropertyShape is which property slots an object has.
	ConflictPropertyShape
	// ConflictVerb is one verb.
	ConflictVerb
	// ConflictVerbScan is a search of an object's verbs.
	ConflictVerbScan
	// ConflictVerbShape is a memoized verb resolution, stale because some verb
	// or ancestry changed anywhere in the store.
	ConflictVerbShape
	// ConflictWaif is a WAIF's properties.
	ConflictWaif
	// ConflictObjectID is an object id the transaction allocated and another
	// commit took first. It is not a read, but it loses and retries like one.
	ConflictObjectID
	// ConflictMapKey is an entry of a map-valued property read through keyed
	// access, or the slot's owner, perms or map type that such access relied on.
	ConflictMapKey
	// ConflictTask is a task's row; Name is the task id.
	ConflictTask
	// ConflictExternal is state outside the store, such as an SQLite database,
	// written since the transaction read it (store_external_reads.go).
	ConflictExternal
	// ConflictPropertyMemoShape is a memoized property resolution, stale
	// because some property slot's presence or clear flag, or some ancestry,
	// changed anywhere in the store.
	ConflictPropertyMemoShape
	// ConflictPlayers is a stale read of the numbered player set.
	ConflictPlayers
	// ConflictChildren is the numbered membership observed by children().
	ConflictChildren
	// ConflictParents is the parent list observed by parents(), ancestors() and isa().
	ConflictParents
)

var conflictKindNames = [...]string{
	ConflictScalar:        "scalar",
	ConflictRelationship:  "relationship",
	ConflictProperty:      "property",
	ConflictPropertyScan:  "property-scan",
	ConflictPropertyShape: "property-shape",
	ConflictVerb:          "verb",
	ConflictVerbScan:      "verb-scan",
	ConflictVerbShape:     "verb-shape",
	ConflictWaif:          "waif",
	ConflictObjectID:      "object-id",
	ConflictMapKey:        "map-key",
	ConflictTask:          "task",
	ConflictExternal:      "external",

	ConflictPropertyMemoShape: "property-memo-shape",
	ConflictPlayers:           "players",
	ConflictChildren:          "children",
	ConflictParents:           "parents",
}

func (k ConflictKind) String() string {
	if int(k) < len(conflictKindNames) {
		return conflictKindNames[k]
	}
	return "unknown"
}

// MarshalText gives a kind its name in JSON.
func (k ConflictKind) MarshalText() ([]byte, error) {
	return []byte(k.String()), nil
}

// ReadConflict is one read that was no longer current at validation. Name is
// the property or verb key, or a WAIF's identity, and is empty for the kinds
// that cover a whole object. ObjID is ObjNothing for a verb-shape or WAIF
// conflict. Read is the version the transaction read and Live the version
// found; Missing means the object, slot or verb is gone, and Live is then 0.
type ReadConflict struct {
	Kind    ConflictKind
	ObjID   types.ObjID
	Name    string
	Read    uint64
	Live    uint64
	Missing bool
	// retryPart identifies a failed map entry or WAIF field without enabling diagnostics.
	retryPart *types.Value
	// staleAtRead: the slot had been rewritten before the transaction read it.
	staleAtRead     bool
	readTimingKnown bool
	// diag is what tracking found out about the read (store_conflict_diag.go).
	diag conflictDiagNote
}

// ConflictLabel names the task a transaction runs for: the object and verb it
// started on.
type ConflictLabel struct {
	Obj  types.ObjID
	Verb string
}

// ConflictLabelCount is the lost commits one label had on a key.
type ConflictLabelCount struct {
	Obj  types.ObjID
	Verb string
	Lost uint64
}

// ConflictCount is the census of one key. Lost counts the lost commits that
// were stale on it and Sole those in which it was the only stale key. Refused
// counts the refused renewals it was stale in. StaleAtRead counts the losses in
// which the read was already stale when it was made. ReadTimingKnown counts
// losses that could be classified from a sampled clock and stored history.
// Labels holds the first maxConflictLabels labels that lost on the key,
// most losses first, and OtherLabels the losses under every other label.
type ConflictCount struct {
	Kind            ConflictKind
	ObjID           types.ObjID
	Name            string
	Lost            uint64
	Sole            uint64
	Refused         uint64
	StaleAtRead     uint64
	ReadTimingKnown uint64
	Labels          []ConflictLabelCount
	OtherLabels     uint64
	Diag            ConflictDiag
}

// ConflictCensus is a copy of the store's census. Keys is ordered most lost
// first, then by kind, object and name. Overflow sums the keys met after the
// census was full; its Kind, ObjID and Name mean nothing. SliceAttempts[i]
// counts the slices that resolved after i+1 attempts; its last element every
// slice that took more than maxSliceAttempts. TotalTicks sums the ticks those
// slices executed over all their attempts, committed and lost; WastedTicks sums
// the ticks of the attempts among them that were discarded and re-run, so it
// never exceeds TotalTicks. Both come from the engine's count of each attempt
// and stay 0 unless tracking is on. EarlyDetection is what the count-only
// early-abort check found (store_early_detect.go); it too stays 0 unless
// tracking is on. Paths is the losses per (key, loser root verb, read site),
// most losses first, and PathOverflow the paths met after maxConflictPaths;
// Verbs is each root verb's slices, retries and committed/wasted ticks, most
// wasted ticks first, and VerbOverflow the verbs met after maxGoodputVerbs
// (store_conflict_diag.go). BuiltinCalls counts the calls of boundary-checking
// builtins by calling site, most first, and BuiltinCallOverflow the calls from
// sites met after maxBuiltinCallSites (store_conflict_paths.go). HotReads is
// the hot-read renewal outcomes per slot, most renewals first, and
// HotReadOverflow those of slots met after maxHotReadKeys; it is separate from
// Keys, so a renewed slot that never lost has no key row. All of these stay
// empty unless tracking is on.
type ConflictCensus struct {
	Contention          Contention
	Projection          ProjectionCounts
	LostTxns            uint64
	RefusedRenewals     uint64
	Keys                []ConflictCount
	Overflow            ConflictCount
	SliceAttempts       []uint64
	TotalTicks          int64
	WastedTicks         int64
	EarlyDetection      EarlyDetection
	Paths               []ConflictPath
	PathOverflow        ConflictPath
	Verbs               []VerbGoodput
	VerbOverflow        VerbGoodput
	BuiltinCalls        []BuiltinCallCount
	BuiltinCallOverflow uint64
	HotReads            []HotReadCount
	HotReadOverflow     HotReadCount
}

type conflictKey struct {
	kind  ConflictKind
	objID types.ObjID
	name  string
}

// ProjectionCounts records validation attempts on changed versions.
type ProjectionCounts struct{ Rescued, Refused, Rebased uint64 }

type conflictCensus struct {
	contention contentionState
	projection ProjectionCounts
	mu         sync.Mutex
	lost       uint64
	refused    uint64
	keys       map[conflictKey]*ConflictCount
	overflow   ConflictCount
	// tracking has transactions sample the clock at their property reads for
	// the census (SetConflictCensusTracking).
	tracking atomic.Bool
	// writers holds, per property slot, the latest versions published with
	// tracking on and who published them; attempts is the attempts histogram.
	// See store_conflict_diag.go.
	writers  map[propertyReadKey]*writerRing
	attempts [maxSliceAttempts + 1]uint64
	// totalTicks and wastedTicks are ConflictCensus.TotalTicks and WastedTicks.
	totalTicks, wastedTicks int64
	// early is ConflictCensus.EarlyDetection.
	early earlyDetection
	// paths/pathOverflow and verbs/verbOverflow are ConflictCensus.Paths,
	// PathOverflow, Verbs and VerbOverflow.
	paths        map[conflictPathKey]*ConflictPath
	pathOverflow ConflictPath
	verbs        map[ConflictLabel]*VerbGoodput
	verbOverflow VerbGoodput
	// builtinCalls and builtinCallOverflow are ConflictCensus.BuiltinCalls and
	// BuiltinCallOverflow (store_conflict_paths.go).
	builtinCalls        map[builtinCallKey]uint64
	builtinCallOverflow uint64
	// hotReads and hotReadOverflow are ConflictCensus.HotReads and
	// HotReadOverflow.
	hotReads        map[propertyReadKey]*HotReadCount
	hotReadOverflow HotReadCount
}

// countLocked returns the row c counts into: its own, or the overflow row once
// the census is full.
func (census *conflictCensus) countLocked(c *ReadConflict) *ConflictCount {
	key := conflictKey{kind: c.Kind, objID: c.ObjID, name: c.Name}
	if count := census.keys[key]; count != nil {
		return count
	}
	if len(census.keys) >= maxConflictKeys {
		return &census.overflow
	}
	count := &ConflictCount{Kind: c.Kind, ObjID: c.ObjID, Name: c.Name}
	lazySet(&census.keys, key, count)
	return count
}

func (count *ConflictCount) addLabel(label ConflictLabel) {
	for i := range count.Labels {
		if l := &count.Labels[i]; l.Obj == label.Obj && l.Verb == label.Verb {
			l.Lost++
			return
		}
	}
	if len(count.Labels) >= maxConflictLabels {
		count.OtherLabels++
		return
	}
	count.Labels = append(count.Labels, ConflictLabelCount{Obj: label.Obj, Verb: label.Verb, Lost: 1})
}

// lostValidation marks tx as having lost a commit to validation and publishes
// what it was stale on. A transaction is published once: one that loses at the
// irreversible-effect boundary and cannot be re-run loses again, on the same
// reads, at its final commit.
func (tx *StoreTxn) lostValidation() {
	tx.validationFail = true
	if tx.lossCounted {
		return
	}
	tx.lossCounted = true
	var lossTicks int64
	if tx.diag != nil && tx.diag.siteFn != nil {
		_, lossTicks = tx.diag.siteFn()
	}
	census := &tx.store.conflicts
	census.mu.Lock()
	defer census.mu.Unlock()
	census.lost++
	var conflicts []ReadConflict
	if tx.meta != nil {
		conflicts = tx.meta.conflicts
	}
	label := tx.conflictLabelValue()
	sole := len(conflicts) == 1
	if tx.diag != nil {
		tx.diag.staleKeys = len(conflicts)
		if len(conflicts) > 0 {
			tx.diag.pending = make([]ContentionEdge, 0, min(len(conflicts), maxConflictPaths))
		}
	}
	for i := range conflicts {
		c := &conflicts[i]
		count := census.countLocked(c)
		count.Lost++
		if sole {
			count.Sole++
		}
		if c.staleAtRead {
			count.StaleAtRead++
		}
		if c.readTimingKnown {
			count.ReadTimingKnown++
		}
		count.addLabel(label)
		if tx.diag != nil {
			tx.addDiagLocked(census, count, c, lossTicks)
		}
	}
	if tx.diag != nil {
		tx.noteEarlyLossLocked(census, lossTicks)
	}
}

type hotReadOutcome uint8

const (
	hotReadRenewed hotReadOutcome = iota
	hotReadRefused
	hotReadDeclined
)

// noteHotReadOutcome counts, on the stale hot slot's HotReads row, what
// renewing a tracking transaction at a read of it did (store_hot_read.go).
func (s *Store) noteHotReadOutcome(key propertyReadKey, outcome hotReadOutcome) {
	census := &s.conflicts
	census.mu.Lock()
	defer census.mu.Unlock()
	count := census.hotReads[key]
	if count == nil {
		if len(census.hotReads) >= maxHotReadKeys {
			count = &census.hotReadOverflow
		} else {
			count = &HotReadCount{ObjID: key.objID, Name: key.name}
			lazySet(&census.hotReads, key, count)
		}
	}
	switch outcome {
	case hotReadRenewed:
		count.Renewed++
	case hotReadRefused:
		count.Refused++
	default:
		count.Declined++
	}
}

// noteRefusedRenewal publishes the carried reads a renewal was refused for.
func (s *Store) noteRefusedRenewal(conflicts []ReadConflict) {
	census := &s.conflicts
	census.mu.Lock()
	defer census.mu.Unlock()
	census.refused++
	for i := range conflicts {
		census.countLocked(&conflicts[i]).Refused++
	}
}

// ConflictCensus returns what commits have lost validation on since the store
// was made or the census last reset.
func (s *Store) ConflictCensus() ConflictCensus {
	census := &s.conflicts
	census.mu.Lock()
	out := ConflictCensus{
		Contention:          census.contention.snapshot(),
		Projection:          census.projection,
		LostTxns:            census.lost,
		RefusedRenewals:     census.refused,
		Keys:                make([]ConflictCount, 0, len(census.keys)),
		Overflow:            census.overflow.snapshot(),
		SliceAttempts:       slices.Clone(census.attempts[:]),
		TotalTicks:          census.totalTicks,
		WastedTicks:         census.wastedTicks,
		EarlyDetection:      census.early.snapshot(),
		PathOverflow:        census.pathOverflow.snapshot(),
		VerbOverflow:        census.verbOverflow.snapshot(),
		BuiltinCalls:        census.builtinCallsLocked(),
		BuiltinCallOverflow: census.builtinCallOverflow,
		HotReadOverflow:     census.hotReadOverflow,
	}
	if len(census.hotReads) > 0 {
		out.HotReads = make([]HotReadCount, 0, len(census.hotReads))
		for _, h := range census.hotReads {
			out.HotReads = append(out.HotReads, *h)
		}
	}
	for _, count := range census.keys {
		out.Keys = append(out.Keys, count.snapshot())
	}
	if len(census.paths) > 0 {
		out.Paths = make([]ConflictPath, 0, len(census.paths))
		for _, p := range census.paths {
			out.Paths = append(out.Paths, p.snapshot())
		}
	}
	if len(census.verbs) > 0 {
		out.Verbs = make([]VerbGoodput, 0, len(census.verbs))
		for _, v := range census.verbs {
			out.Verbs = append(out.Verbs, v.snapshot())
		}
	}
	census.mu.Unlock()
	out.Contention.sort()
	slices.SortFunc(out.HotReads, func(a, b HotReadCount) int {
		return cmp.Or(
			cmp.Compare(b.Renewed, a.Renewed),
			cmp.Compare(a.ObjID, b.ObjID),
			cmp.Compare(a.Name, b.Name),
		)
	})
	slices.SortFunc(out.Paths, func(a, b ConflictPath) int {
		return cmp.Or(
			cmp.Compare(b.Lost, a.Lost),
			cmp.Compare(b.WastedTicks, a.WastedTicks),
			cmp.Compare(a.Kind, b.Kind),
			cmp.Compare(a.ObjID, b.ObjID),
			cmp.Compare(a.Name, b.Name),
			cmp.Compare(a.Loser.Obj, b.Loser.Obj),
			cmp.Compare(a.Loser.Verb, b.Loser.Verb),
			compareSite(a.ReadSite, b.ReadSite),
		)
	})
	slices.SortFunc(out.Verbs, func(a, b VerbGoodput) int {
		return cmp.Or(
			cmp.Compare(b.WastedTicks, a.WastedTicks),
			cmp.Compare(b.Retries(), a.Retries()),
			cmp.Compare(a.Verb.Obj, b.Verb.Obj),
			cmp.Compare(a.Verb.Verb, b.Verb.Verb),
		)
	})
	slices.SortFunc(out.Keys, func(a, b ConflictCount) int {
		return cmp.Or(
			cmp.Compare(b.Lost, a.Lost),
			cmp.Compare(a.Kind, b.Kind),
			cmp.Compare(a.ObjID, b.ObjID),
			cmp.Compare(a.Name, b.Name),
		)
	})
	return out
}

// snapshot copies count with its labels ordered most losses first, then by
// object and verb.
func (count *ConflictCount) snapshot() ConflictCount {
	out := *count
	out.Diag = count.Diag.snapshot()
	out.Labels = slices.Clone(count.Labels)
	slices.SortFunc(out.Labels, func(a, b ConflictLabelCount) int {
		return cmp.Or(
			cmp.Compare(b.Lost, a.Lost),
			cmp.Compare(a.Obj, b.Obj),
			cmp.Compare(a.Verb, b.Verb),
		)
	})
	return out
}

// ResetConflictCensus empties the census. It leaves tracking as it is.
func (s *Store) ResetConflictCensus() {
	census := &s.conflicts
	census.mu.Lock()
	defer census.mu.Unlock()
	census.lost, census.refused = 0, 0
	census.contention = contentionState{}
	census.projection = ProjectionCounts{}
	census.keys = nil
	census.overflow = ConflictCount{}
	census.attempts = [maxSliceAttempts + 1]uint64{}
	census.totalTicks, census.wastedTicks = 0, 0
	census.early.reset()
	census.paths, census.pathOverflow = nil, ConflictPath{}
	census.verbs, census.verbOverflow = nil, VerbGoodput{}
	census.builtinCalls, census.builtinCallOverflow = nil, 0
	census.hotReads, census.hotReadOverflow = nil, HotReadCount{}
}

// SetConflictCensusTracking switches the sampling of the clock at each first
// read of a property slot, which is what StaleAtRead is counted from. It takes
// effect for transactions begun afterwards.
func (s *Store) SetConflictCensusTracking(on bool) {
	s.conflicts.tracking.Store(on)
}

// Conflicts returns the reads the last validation of tx found stale. It is
// empty when that validation passed.
func (tx *StoreTxn) Conflicts() []ReadConflict {
	if tx == nil || tx.meta == nil {
		return nil
	}
	out := slices.Clone(tx.meta.conflicts)
	// Retry hints belong to the failed attempt. Exposing a pointer into its
	// keyed reads would retain captured values and change conflict equality.
	for i := range out {
		out[i].retryPart = nil
	}
	return out
}

// StaleReads describes up to limit of the reads the last validation of tx found
// stale, for a log line.
func (tx *StoreTxn) StaleReads(limit int) string {
	var out strings.Builder
	conflicts := tx.Conflicts()
	for i, c := range conflicts {
		if i == limit {
			fmt.Fprintf(&out, " and %d more", len(conflicts)-limit)
			break
		}
		if i > 0 {
			out.WriteByte(' ')
		}
		fmt.Fprintf(&out, "%s:#%d", c.Kind, c.ObjID)
		if c.Name != "" {
			out.WriteString("." + c.Name)
		}
		if c.Missing {
			out.WriteString("(gone)")
		}
	}
	return out.String()
}

// SetConflictLabel names the task tx runs for, for the census.
func (tx *StoreTxn) SetConflictLabel(obj types.ObjID, verb string) {
	if tx != nil && !tx.direct {
		tx.ensureMeta().conflictLabel = ConflictLabel{Obj: obj, Verb: verb}
	}
}

// propertyWasStaleAtRead reports whether the slot key had already been
// rewritten when tx first read it at version read. It walks the object's
// images oldest first, past the one holding the version read, to the first
// image in which the slot differs; that image's publication is the first
// rewrite. The rewrite is dated by the image's version, not the slot's: a
// chparent reseeds an inherited slot with its new ancestor's slot version,
// which says nothing about when this object changed. Every image newer than
// tx's snapshot is still in history, because tx's read timestamp holds the
// history floor at or below it. The caller holds store.mu, as validation does.
//
// A committer draws its timestamp before it publishes, so a read that samples
// the clock inside that window sees the rewrite's timestamp without its image
// and is counted stale although a read at the current clock would have
// returned the same version. Counting only rewrites strictly before the sample
// would instead miss every read made while the rewriting commit was still the
// newest in the store, which is the common case.
func (tx *StoreTxn) propertyWasStaleAtRead(key propertyReadKey, read uint64) (stale, known bool) {
	if tx.meta == nil {
		return false, false
	}
	sampled, ok := tx.meta.readClocks[key]
	if !ok {
		return false, false
	}
	s := tx.store
	history := s.historyHead(key.objID).entries()

	passedRead := false
	rewrittenAt := func(image *Object) (uint64, bool) {
		if validLiveObject(image) {
			if _, prop, present := image.properties.find(key.name); present && prop.version == read {
				passedRead = true
				return 0, false
			}
		}
		if !passedRead {
			return 0, false
		}
		return objectVersion(image), true
	}
	for i := range history {
		if at, found := rewrittenAt(history[i].obj); found {
			return at <= sampled, true
		}
	}
	if live := s.loadImage(key.objID); live != nil {
		if at, found := rewrittenAt(live); found {
			return at <= sampled, true
		}
	}
	return false, false
}
