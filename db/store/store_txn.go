package store

import (
	"context"
	"math"
	"sync/atomic"
	"time"

	"github.com/MongooseMoo/barn/internal/commitgate"
	"github.com/MongooseMoo/barn/types"
)

// objectReadSet owns the object-version dependencies discarded together at a
// successful coarse flush. Its zero value is empty; reads allocate nil maps on demand.
type objectReadSet struct {
	scalarReads flatReads[types.ObjID, uint64]
	// existenceReads are objects only known to exist: name, owner and flags
	// may change. The value is the scalar version seen, for readPublishedAfter.
	existenceReads    flatReads[types.ObjID, uint64]
	relationshipReads flatReads[types.ObjID, uint64]
	parentsReads      flatReads[types.ObjID, uint64]
	locationReads     flatReads[types.ObjID, locationRead]
	childrenReads     flatReads[types.ObjID, uint64]
	propertyReads     flatReads[propertyReadKey, uint64]
	// accessReads are slots a statement only showed to be readable: their
	// values may change.
	accessReads        flatReads[propertyReadKey, propertyAccess]
	propertyScans      flatReads[types.ObjID, uint64]
	propertyShapeScans flatReads[types.ObjID, uint64]
	verbReads          flatReads[verbKey, uint64]
	verbScans          flatReads[types.ObjID, uint64]
}

// propertyAccess is what reading a slot depends on besides its value. version
// is the slot version seen, for readPublishedAfter and diagnostics.
type propertyAccess struct {
	owner   types.ObjID
	perms   PropertyPerms
	defined bool
	version uint64
}

func accessOf(prop Property) propertyAccess {
	return propertyAccess{owner: prop.owner, perms: prop.perms, defined: prop.defined, version: prop.version}
}

func (a propertyAccess) holds(live Property) bool {
	return !live.clear && live.owner == a.owner && live.perms == a.perms && live.defined == a.defined
}

// txnWalkScratch holds the lazily-allocated ancestry-walk buffers of a
// transaction. Keeping these out of StoreTxn shrinks every short-lived snapshot
// by ~360 bytes.
type txnWalkScratch struct {
	verb        verbScratch
	prop        propScratch
	descendants plainScratch
}

// txnStagedWrites holds staged write maps other than propertyWrites (which stays
// directly on StoreTxn for the hot defined-property-write path). Every field
// here has the same renewal disposition (declines unless empty) and stays nil
// on read-only and property-value-only transactions.
type txnStagedWrites struct {
	scalarWrites              map[types.ObjID]objectScalarWrite
	relationshipWrites        map[types.ObjID]objectRelationshipWrite
	propertyDefines           map[propertyWriteKey]*propertyDefine
	propertyDefinitionDeletes map[propertyWriteKey]string
	propertyRenames           map[propertyWriteKey]propertyRename
	propertyDeletes           map[propertyWriteKey]string
	verbWrites                map[verbKey]verbWrite
	verbEdits                 []verbListEdit // verbs added and deleted, in order
	// verbShape is set once the txn changed anything about a verb but its code.
	verbShape      bool
	createdObjects map[types.ObjID]*Object
	createdOver    map[types.ObjID]*Object // numbered tombstones the staged creates may replace
	createdWaifs   []types.WeakWaif
	recycleWrites  map[types.ObjID]bool
	// reseeded holds the objects whose inherited slots this txn rebuilt after
	// a change of parents. It read each one's properties whole, and its commit
	// publishes the table in its private view (publishReseededSlots), so none
	// of their earlier slot writes stay staged.
	reseeded map[types.ObjID]bool
	// lastMoves holds the last_move maps this txn's moves built, by second
	// and source. A map value is immutable, so a move in the same second
	// from the same source shares the earlier one's equal map.
	lastMoves [2]lastMoveMemo
}

// lastMoveMemo is one last_move map MoveObject built.
type lastMoveMemo struct {
	at     int64
	source types.ObjID
	value  types.Value
}

// lastMove returns the last_move map of a move at Unix second at from
// source: {"time" -> at, "source" -> source}, as Toast records it.
func (s *txnStagedWrites) lastMove(at int64, source types.ObjID) types.Value {
	for i := range s.lastMoves {
		if memo := &s.lastMoves[i]; memo.value.Type() == types.TYPE_MAP && memo.at == at && memo.source == source {
			return memo.value
		}
	}
	value := types.NewMap([][2]types.Value{
		{types.NewStr("time"), types.NewInt(at)},
		{types.NewStr("source"), types.NewObj(source)},
	})
	s.lastMoves[1] = s.lastMoves[0]
	s.lastMoves[0] = lastMoveMemo{at: at, source: source, value: value}
	return value
}

func (s *txnStagedWrites) hasObjectWrites() bool {
	return len(s.scalarWrites) > 0 || len(s.relationshipWrites) > 0 || len(s.propertyDefines) > 0 ||
		len(s.propertyDefinitionDeletes) > 0 || len(s.propertyRenames) > 0 || len(s.propertyDeletes) > 0 ||
		len(s.verbWrites) > 0 || len(s.verbEdits) > 0 || len(s.createdObjects) > 0 || len(s.recycleWrites) > 0 || len(s.reseeded) > 0
}

func (s *txnStagedWrites) hasTopology() bool {
	return len(s.createdObjects) > 0 || len(s.relationshipWrites) > 0 || len(s.recycleWrites) > 0 ||
		s.verbShape || len(s.propertyDefines) > 0 || len(s.propertyDefinitionDeletes) > 0 ||
		len(s.propertyRenames) > 0
}

func (s *txnStagedWrites) stagedEntries() int {
	return len(s.createdObjects) + len(s.scalarWrites) + len(s.relationshipWrites) +
		len(s.propertyDefinitionDeletes) + len(s.propertyRenames) + len(s.propertyDefines) +
		len(s.propertyDeletes) + len(s.verbWrites) + len(s.verbEdits) + len(s.recycleWrites) + len(s.reseeded)
}

func (s *txnStagedWrites) clear() {
	clear(s.scalarWrites)
	clear(s.relationshipWrites)
	clear(s.propertyDefines)
	clear(s.propertyDefinitionDeletes)
	clear(s.propertyRenames)
	clear(s.propertyDeletes)
	clear(s.verbWrites)
	clear(s.verbEdits)
	s.verbEdits, s.verbShape = s.verbEdits[:0], false
	clear(s.createdObjects)
	clear(s.createdOver)
	s.createdWaifs = nil
	clear(s.recycleWrites)
	clear(s.reseeded)
}

// txnMeta holds cold per-transaction metadata (escalation grants, commit hooks,
// memo hit lists, conflicts, and conflict labels) lazily.
type txnMeta struct {
	recycledReads  []recycledRead
	directoryScans []directoryScan
	// playersReadThrough advances across this transaction's own coarse player
	// mutations without replacing the timestamp used to read other objects.
	playersReadThrough uint64
	exclusiveGrant     *commitgate.Grant
	grantSeq           uint64 // Store.exclusiveGrantSeq of exclusiveGrant while gateExempt
	gateWait           func(time.Duration, bool)
	commitContext      context.Context
	externalEpoch      externalEpochs
	holdClock          uint64
	verbMemoHits       []verbResolveKey

	objectBytes objectBytesMemo

	// verbMemoSeen holds, per memo entry, what recordVerbMemoHit has already
	// recorded for this txn. It is dropped wherever the scan marks are.
	verbMemoSeen map[*verbDispatchMemoEntry]uint8
	// One shared property memo hit is enough for many read-only slices.
	firstPropMemoHit [1]propMemoHit
	propMemoHits     []propMemoHit
	newReads         []propertyReadKey
	conflicts        []ReadConflict
	// heldVersions are the versions at which validation found a read slot still
	// holding what was read (holdsReadValue).
	heldVersions  map[propertyReadKey]uint64
	conflictLabel ConflictLabel
	readClocks    map[propertyReadKey]uint64
	replayReads   *ReplayReads
	valueSizes    types.ValueSizer
	quotaSizes    map[types.CollectionSizeKey]*quotaCollectionEntry
	// WAIF class resolutions belong to this snapshot and are rebuilt after
	// renewing. The dependency read sets are carried and validated separately.
	waifClasses map[types.ObjID]*types.WaifLayout
}

// lastPropWriteCache keeps the two most recently recorded local slots, so
// alternating assignments reuse the staged write and the private slot.
// Operations that change bindings, slot metadata or staging clear it.
type lastPropWriteCache struct {
	slots [2]localPropWrite
	next  int
	named *Object // private object with a staged name and scalar read
}

type localPropWrite struct {
	objID     types.ObjID
	queryName string
	key       string
	obj       *Object
	pw        *propertyWrite
	prop      *Property // staged write, staged definition or unchanged snapshot slot
	unchanged bool
	slot      privateSlot
}

type StoreTxn struct {
	objectReadSet
	pin               *readerPin
	slot              *sliceStorage
	readOnlyMode      bool
	readOnlyEscalated bool
	readTS            uint64
	store             *Store
	objects           flatReads[types.ObjID, *Object]
	owned             map[types.ObjID]objectFacets
	propertyWrites    map[propertyWriteKey]*propertyWrite
	lastPropWrite     *lastPropWriteCache
	waifs             map[types.WaifIdentity]*waifTxnImage

	// mapKeys holds per-key dependencies and writes on map-valued slots
	// reached through keyed access (store_txn_mapkeys.go). A slot with a
	// whole read in propertyReads is validated by that read instead.
	mapKeys     map[propertyReadKey]*mapKeyState
	maxObjID    types.ObjID
	highWaterID types.ObjID
	verbResolve map[verbResolveKey]verbResolveEntry
	propResolve *propResolveCache
	// verbResolveGen moves on every write that can change a record verbResolve
	// already holds: overwriting a key, dropping the map or replacing it. A
	// record filed under a new key leaves it unchanged.
	// verbSites holds, per call site, a copy of a verbResolve record and the
	// generation it was copied at; while the generation is unchanged the copy
	// is what the map holds (store_verb_call_site.go).
	verbResolveGen uint64
	verbSites      *[verbSiteSlots]verbSiteRecord
	// Immutable scalar reads kept hot across repeated calls. See Valid and
	// ObjectFlags. Rebinding the view or dropping marks invalidates both.
	seenValid     seenObjects
	lastFlags     *Object
	lastAncestors *ancestorListMemo
	ancestry      *ancestryMemo
	walk          *txnWalkScratch
	staged        *txnStagedWrites
	meta          *txnMeta
	commitControl *CommitControl
	// A normal task reads and finishes its own row even on a read-only
	// slice. Keep those entries inline without allocating meta or staged.
	taskReads, taskWrites taskRowSet
	// taskStates are the saved forms of tasks this commit stops or starts.
	taskStates []TaskState
	recycled   []types.Value // StageRecycled
	// diag records sites and values for the census; it is set only on a
	// transaction begun with tracking on (store_conflict_diag.go).
	diag        *txnConflictDiag
	terminalErr types.ErrorCode

	// Compact flags packed together.
	// released guards the readTS deregistration (history GC) so the floor
	// registration is removed exactly once however many times Release is
	// called. See store_history_gc.go.
	released    atomic.Bool
	readPlayers bool
	direct      bool
	// locked is set on the private writer of writeNow, whose caller holds
	// store.mu.Lock for the writer's whole life.
	locked     bool
	gateExempt bool // set on the txn of an escalated attempt; its Commit skips the shared commit gate (the runtime holds it exclusively)
	// externalRead is set once the txn has read external state at external
	// write epoch externalEpoch (store_external_reads.go).
	externalRead bool
	// A read-only I/O prefix must validate before its effects are released.
	ioPrefix bool
	// overlapsHold is set when the snapshot may include part of an attempt
	// that held the commit gate exclusively and had not yet committed: its
	// boundary publications and live mutations are visible at once, its later
	// writes only at its commit. holdClock is the clock at that hold's grant
	// (0 when the hold is not known): everything the holder published carries
	// a later version. A transaction that read such a version is validated and
	// committed like a writer even when it stages nothing (mustValidateReads).
	overlapsHold bool
	// slotSources is set while the txn has staged an owner or permissions that a
	// new inherited slot copies: a property's, or the owner of an object.
	slotSources    bool
	validationFail bool
	// usedVerbMemo: this txn resolved at least one verb through the store-level
	// dispatch memo, so it carries no per-ancestor verb-scan marks for that
	// resolution and checks its immutable path if the dispatch epoch advances.
	usedVerbMemo     bool
	verbMemoDisabled bool
	// privateVerbShape: this txn privately changed which verb a lookup can
	// resolve to (deleted a verb or changed validity). Until then
	// its private copies share verb lists and parents with the snapshot, so
	// property-value writes leave store-level verb dispatch valid.
	privateVerbShape bool
	usedPropMemo     bool
	propMemoDisabled bool
	liveMutated      bool
	// trackNewReads is set for the one lookup FindPropertyRenewing makes;
	// newReads then lists the property slots that lookup read for the first
	// time in this txn. See store_hot_read.go.
	trackNewReads bool
	// carriedReads is set on a transaction renewed with reads made on an
	// earlier snapshot, whose marks an unmoved clock does not vouch for
	// (snapshotStillCurrentLocked).
	carriedReads     bool
	lossCounted      bool
	sampleReadClocks bool
}

func (tx *StoreTxn) walkScratch() *txnWalkScratch {
	if tx.walk == nil {
		tx.walk = new(txnWalkScratch)
	}
	return tx.walk
}

func (tx *StoreTxn) ensureStage() *txnStagedWrites {
	if tx.staged == nil {
		tx.staged = new(txnStagedWrites)
	}
	return tx.staged
}

func (tx *StoreTxn) ensureMeta() *txnMeta {
	if tx.meta == nil {
		if tx.slot != nil {
			tx.meta = &tx.slot.meta
		} else {
			tx.meta = new(txnMeta)
		}
		tx.meta.conflictLabel.Obj = types.ObjNothing
	}
	return tx.meta
}

func (tx *StoreTxn) clearLastPropWrite() {
	if tx != nil && tx.lastPropWrite != nil {
		*tx.lastPropWrite = lastPropWriteCache{}
	}
}

// HasConflictDiag reports whether conflict census diagnostics are active on tx.
func (tx *StoreTxn) HasConflictDiag() bool {
	return tx != nil && tx.diag != nil
}

func (tx *StoreTxn) holdClockVal() uint64 {
	if tx.meta == nil {
		return 0
	}
	return tx.meta.holdClock
}

func (tx *StoreTxn) playersReadThroughVal() uint64 {
	if tx.meta == nil {
		return 0
	}
	return tx.meta.playersReadThrough
}

func (tx *StoreTxn) conflictLabelValue() ConflictLabel {
	if tx.commitControl != nil {
		return tx.commitControl.Label
	}
	if tx.meta == nil {
		return ConflictLabel{Obj: types.ObjNothing}
	}
	return tx.meta.conflictLabel
}

func (tx *StoreTxn) createdObject(id types.ObjID) *Object {
	if tx.staged == nil {
		return nil
	}
	return tx.staged.createdObjects[id]
}

func (tx *StoreTxn) isRecycledStaged(id types.ObjID) bool {
	return tx.staged != nil && tx.staged.recycleWrites[id]
}

// lazySet inserts into a possibly-nil map, allocating it on first insert. The
// write-staging and read-dependency maps on StoreTxn are left nil by
// BeginSnapshot; only an actual stage or read mark allocates. A nil map is
// indistinguishable from an empty one for read/range/delete/len/validate/commit,
// so only inserts need this guard.
func lazySet[K comparable, V any](m *map[K]V, k K, v V) {
	if *m == nil {
		*m = make(map[K]V)
	}
	(*m)[k] = v
}

func (s *Store) BeginSnapshot(readTS uint64) *StoreTxn {
	return s.beginSnapshot(new(StoreTxn), readTS)
}

func (s *Store) beginSnapshot(tx *StoreTxn, readTS uint64) *StoreTxn {
	// Allocate the transaction header outside the lock so we can use its span
	// address to select a contention-free lock shard across cores.
	tx.store = s
	shard := ptrShard(tx)
	var gen uint64
	if readTS == 0 {
		// Sampled before the clock: any exclusive hold active when the clock is
		// read was then either already active (odd) or taken since (moved).
		gen = s.commitGate.ExclusiveGeneration()
	}
	s.mu.RLockShard(shard)

	// A snapshot taken at an explicit timestamp (tests) may fall inside any
	// past hold, so it is always treated as overlapping an unknown one.
	overlapsHold, holdClock := true, uint64(0)
	if readTS == 0 {
		readTS = tx.pinCurrent(shard)
		// The grant clock is read between the two generation samples, so when
		// they agree it belongs to the hold active at both, or to an earlier one
		// (smaller, which only makes the tests below more cautious). When they
		// differ a hold began or ended meanwhile and which one is not known.
		grantClock := s.exclusiveGrantClock.Load()
		switch after := s.commitGate.ExclusiveGeneration(); {
		case after != gen:
		case gen&1 == 1 && readTS > grantClock:
			holdClock = grantClock
		default:
			overlapsHold = false
		}
	} else {
		tx.pin = s.readers.pin(shard, readTS)
	}
	// The timestamp is registered before returning, with the current-clock sample
	// (when requested) confirmed after pinning. The matching
	// deregistration is StoreTxn.Release, which every holder calls when it is done
	// with the transaction. There is no finalizer backstop: a runtime finalizer
	// takes a process-wide runtime lock on every begin and release (issue #1260).
	tx.readTS = readTS
	tx.maxObjID = s.maxObjectID()
	tx.highWaterID = s.highWater()
	tx.overlapsHold = overlapsHold
	sampleReadClocks := s.conflicts.tracking.Load()
	s.mu.RUnlockShard(shard)

	if holdClock != 0 {
		tx.ensureMeta().holdClock = holdClock
	}
	if sampleReadClocks {
		tx.sampleReadClocks = true
		tx.diag = &txnConflictDiag{definer: types.ObjNothing}
	}
	return tx
}

// writerKeepLimit bounds what the store's writeNow writer keeps between writes.
// Maps never shrink, so a writer that staged more entries or cached more objects
// than this is dropped after its write instead of reused: one wide write does
// not pin its maps for the life of the store. An ordinary direct write touches one to three objects.
const writerKeepLimit = 256

// lockedWriter resets the store's one writeNow writer and returns it. The caller
// holds store.mu.Lock until the writer is done, so the writer is never in use
// twice. It reads the store as it is now and registers no read timestamp,
// because it is never validated or released. The reset names everything it
// keeps (emptied maps and walk scratch); every other field starts at its zero
// value, so nothing staged by an earlier write survives.
func (s *Store) lockedWriter() *StoreTxn {
	w := &s.writer
	objects, owned := w.objects, w.owned
	clear(objects.more)
	clear(owned)
	*w = StoreTxn{
		readTS:         math.MaxUint64,
		store:          s,
		locked:         true,
		objects:        objects,
		owned:          owned,
		propertyWrites: w.propertyWrites,
		walk:           w.walk,
		staged:         w.staged,
		maxObjID:       s.maxObjectID(),
		highWaterID:    s.highWater(),
	}
	w.clearStagedWrites()
	return w
}

// writeNow is how the direct transaction writes: op runs on the store's writer,
// which reads the live store under store.mu.Lock, and what it staged is
// published before the lock is released. Nothing else can run between the reads
// and the publication, so there is nothing to validate. A failed op publishes
// nothing.
func (s *Store) writeNow(op func(w *StoreTxn) types.ErrorCode) types.ErrorCode {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.lockedWriter()
	errCode := op(w)
	wide := w.stagedEntries() > writerKeepLimit || w.objects.len() > writerKeepLimit
	if errCode == types.E_NONE && w.hasStagedWrites() {
		// The writer staged each definition on its definer only; the store walks
		// the definer's children as they are now, under this lock.
		writes := w.writesByObject()
		w.publishStagedLocked(&writes, s.clock.Load()+1, true, nil)
		s.recordPublished(&writes, nil, nil)
	}
	if wide {
		s.writer = StoreTxn{}
	}
	return errCode
}

// live reports whether tx reads the store as it is now: the shared direct
// transaction, or a writeNow writer. Neither is validated, so neither records
// reads or memoizes resolutions.
func (tx *StoreTxn) live() bool {
	return tx.direct || tx.locked
}

func (tx *StoreTxn) ReadTimestamp() uint64 {
	if tx == nil {
		return 0
	}
	if tx.direct {
		return tx.store.readTimestamp()
	}
	return tx.readTS
}

// IsDirect reports whether this is the store-owned pass-through transaction.
// Host side effects use it to preserve immediate behavior outside a retryable
// task while database operations remain single-spelled on StoreTxn.
func (tx *StoreTxn) IsDirect() bool {
	return tx != nil && tx.direct
}

// HasStagedTopology reports whether the txn has staged TOPOLOGY writes that a coarse
// builtin would read stale from the live store mid-task: created objects (absent from
// live), relationship writes (location/contents/children), verb edits other than code, or
// property definitions and their deletions (the slot names a coarse create, chparent
// or recycle copies from live parents), and the owners and permissions such a copy
// takes. Property-value, other scalar and verb-CODE writes are not included. A
// verb-list deletion crosses this boundary through CommitAndRenew; the legacy
// unvalidated flush remains only for the other coarse-immediate topology.
func (tx *StoreTxn) HasStagedTopology() bool {
	return tx != nil && (tx.slotSources || (tx.staged != nil && tx.staged.hasTopology()))
}

// HasStagedVerbShape reports whether a coarse builtin must cross a normal
// validating commit-and-renew boundary before it reads or mutates live verbs.
func (tx *StoreTxn) HasStagedVerbShape() bool {
	return tx != nil && tx.staged != nil && tx.staged.verbShape
}

// HasWrites reports whether a commit has anything to do: staged writes to
// publish, or an external read to validate (store_external_reads.go).
func (tx *StoreTxn) HasWrites() bool {
	return tx != nil && !tx.direct && tx.terminalErr == types.E_NONE && (tx.hasStagedWrites() || tx.mustValidateReads())
}

// mustValidateReads reports whether the transaction's reads must be validated
// at commit even when it staged nothing: it read external state
// (store_external_reads.go), or it read something an exclusive holder
// published before committing the rest of its attempt (overlapsHold). Commit
// then waits on the shared gate for that holder to commit and validates every
// read against it. A transaction that read nothing the holder published is
// serialized at its snapshot, before the holder, as any read-only one is. A
// transaction whose own attempt holds the gate (gateExempt) is exempt: nothing
// else commits before it.
func (tx *StoreTxn) mustValidateReads() bool {
	return tx.readOnlyEscalated || tx.externalRead || tx.ioPrefix || tx.hasRecycledReads() || (tx.overlapsHold && !tx.gateExempt && (tx.hasDirectoryScans() || tx.readPublishedAfter(tx.holdClockVal())))
}

// readPublishedAfter reports whether any read recorded in the read set saw a
// version published after clock. These are the versions validation checks.
func (tx *StoreTxn) readPublishedAfter(clock uint64) bool {
	for _, reads := range [...]*flatReads[types.ObjID, uint64]{&tx.scalarReads, &tx.existenceReads, &tx.relationshipReads, &tx.parentsReads, &tx.childrenReads, &tx.propertyScans, &tx.propertyShapeScans, &tx.verbScans} {
		for _, version := range reads.all {
			if version > clock {
				return true
			}
		}
	}
	for _, read := range tx.locationReads.all {
		if read.version > clock {
			return true
		}
	}
	for _, version := range tx.propertyReads.all {
		if version > clock {
			return true
		}
	}
	for _, read := range tx.accessReads.all {
		if read.version > clock {
			return true
		}
	}
	for _, st := range tx.mapKeys {
		if st.version > clock {
			return true
		}
	}
	for _, version := range tx.verbReads.all {
		if version > clock {
			return true
		}
	}
	for _, image := range tx.waifs {
		if image.base.Timestamp() > clock {
			return true
		}
	}
	// Memoized verb and property resolutions record no per-object versions
	// along their paths; they may reflect a shape change made after clock.
	return tx.readPlayers && max(tx.readTS, tx.playersReadThroughVal()) > clock ||
		tx.usedVerbMemo && tx.store.dispatch.shapeChangeTS.Load() > clock ||
		tx.usedPropMemo && tx.store.props.shapeChangeTS.Load() > clock
}

func (tx *StoreTxn) hasStagedWrites() bool {
	return tx != nil && (tx.hasObjectWrites() || tx.taskWrites.have)
}

// hasObjectWrites reports staged writes other than task rows.
func (tx *StoreTxn) hasObjectWrites() bool {
	return tx.hasWaifWrites() || len(tx.propertyWrites) > 0 || (tx.staged != nil && tx.staged.hasObjectWrites())
}

// markTerminal records an operation/apply failure that cannot become valid by
// retrying this transaction. The physical private maps remain available for error
// handling and diagnostics, while HasWrites becomes false so runtime lifecycle
// boundaries cannot publish a transaction after its terminal commit failed.
func (tx *StoreTxn) markTerminal(errCode types.ErrorCode) types.ErrorCode {
	if tx != nil && errCode != types.E_NONE && !tx.validationFail && tx.terminalErr == types.E_NONE {
		tx.terminalErr = errCode
	}
	return errCode
}

func (tx *StoreTxn) ValidationFailed() bool {
	return tx != nil && !tx.direct && tx.validationFail
}

// BindExclusiveGrant requires a live capability from this store's gate.
func (tx *StoreTxn) BindExclusiveGrant(grant *commitgate.Grant) {
	if tx == nil || tx.direct {
		return
	}
	if grant == nil || !grant.Owns(&tx.store.commitGate, commitgate.Exclusive) {
		panic("transaction requires a live exclusive commit grant")
	}
	m := tx.ensureMeta()
	m.exclusiveGrant, tx.gateExempt = grant, true
	m.grantSeq = tx.store.exclusiveGrantSeq.Load()
}

// ClearCommitGateExemption re-arms the shared gate for a retryable txn that
// outlived its escalated attempt. Terminal failures are not recommittable.
func (tx *StoreTxn) ClearCommitGateExemption() {
	if tx != nil && !tx.direct {
		tx.gateExempt = false
		if tx.meta != nil {
			tx.meta.exclusiveGrant = nil
			tx.meta.grantSeq = 0
		}
	}
}

// IsCommitGateExempt reports whether this txn belongs to an attempt whose
// runtime holds the commit gate exclusively. Anything that would re-enter the
// gate from inside that attempt (a checkpoint, or a hook task committing an
// ordinary txn) must wait until the runtime releases it.
func (tx *StoreTxn) IsCommitGateExempt() bool {
	return tx != nil && !tx.direct && tx.gateExempt
}

// SetCommitWaitObserver carries occupancy accounting through transaction renewals.
// Commit itself remains noncancellable once publication has begun. The observer
// gets each shared gate wait and whether the request queued behind Exclusive.
func (tx *StoreTxn) SetCommitWaitObserver(waited func(wait time.Duration, blocked bool)) {
	if tx != nil && (waited != nil || tx.meta != nil) {
		tx.ensureMeta().gateWait = waited
	}
}

// CommitControl groups the admission context, wait observer and conflict
// identity owned by one execution slice. It lives until the slice's last
// transaction has been released, including replacements created by renewal.
type CommitControl struct {
	Context    context.Context
	Retry      *RetryGuard
	predicted  []retryKey
	Foreground bool
	Waited     func(wait time.Duration, blocked bool)
	// Idle, when set, is told that the slice waits for another task's retry.
	// The function it returns ends the wait.
	Idle  func() func()
	Label ConflictLabel
}

// BindCommitControl supplies the reusable execution slice state without
// creating transaction metadata.
func (tx *StoreTxn) BindCommitControl(control *CommitControl) { tx.commitControl = control }

func (tx *StoreTxn) commitWaitObserver() func(time.Duration, bool) {
	if control := tx.commitControl; control != nil {
		return control.Waited
	}
	if tx.meta != nil {
		return tx.meta.gateWait
	}
	return nil
}

func (tx *StoreTxn) commitContextOrBackground() context.Context {
	if control := tx.commitControl; control != nil && control.Context != nil {
		return control.Context
	}
	if tx.meta == nil || tx.meta.commitContext == nil {
		return context.Background()
	}
	return tx.meta.commitContext
}

// SetCommitContext permits cancellation while waiting for shared admission.
// Once admission succeeds, validation and publication run to completion.
func (tx *StoreTxn) SetCommitContext(ctx context.Context) {
	if tx != nil && (ctx != nil || tx.meta != nil) {
		tx.ensureMeta().commitContext = ctx
	}
}
