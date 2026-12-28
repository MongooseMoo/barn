package store

import (
	"sync"
	"sync/atomic"

	"github.com/MongooseMoo/barn/sourcekey"
	"github.com/MongooseMoo/barn/types"
)

// store_verb_call_site.go — call-dispatch lookups made from one call site.
//
// A verb called in a loop resolves through findVerb, which looks its record up
// in tx.verbResolve by (object, name) and then re-checks the dispatch memo entry
// that record names (lookupVerbDispatchMemo). The record lookup hashes the verb
// name on every call. A caller that makes the same call from one place over and
// over (an OP_CALL_VERB instruction) passes a VerbCallSite instead, and the txn
// keeps a copy of the record that site last used, stamped with verbResolveGen.
// Every write that can change a record already in tx.verbResolve (overwriting
// a key, dropping the map, replacing it at resolveCacheCap) moves the
// generation; filing a record under a key the map does not hold changes no
// existing record and leaves it. So while it is unchanged the copy is exactly
// what tx.verbResolve[key] holds.
// The lookup then runs lookupVerbDispatchMemo on the copy, which is what findVerb
// does with the map's record: same validation, same marks, same result. Anything
// else falls back to findVerb itself.
//
// The copy is per transaction (a StoreTxn is single-goroutine); the VerbCallSite
// shared by every task can retain immutable walk descriptors, never a verb,
// object image, transaction, read mark or Store.

// A call site identifies an instruction. Slots come from a process-wide
// counter, so sites that run together collide by chance. On the real workload
// 128 slots missed 27% of lookups, 256 23%, and 4096 still 17%: the rest are
// first uses in a slice.
const verbSiteSlots = 256

// VerbCallSite names one verb call instruction. Two descriptors survive
// suspension and are checked against the actual name and receiver as well as
// the store identity and the ordinary dispatch shape clock on every reuse.
type VerbCallSite struct {
	slot  uint32
	next  atomic.Uint32
	paths [2]atomic.Pointer[verbSitePath]
}

type verbSitePath struct {
	domain *byte
	key    verbResolveKey
	memo   *verbDispatchMemoEntry
}

func (site *VerbCallSite) remember(domain *byte, key verbResolveKey, memo *verbDispatchMemoEntry) {
	if domain == nil {
		return
	}
	// A memo belongs to one store and lookup key. Reuse its descriptor
	// across evictions, so cycling through three receivers stays allocation-free.
	next := memo.sitePath.Load()
	if next == nil {
		next = &verbSitePath{domain, key, memo}
		memo.sitePath.Store(next)
	}
	for i := range site.paths {
		path := site.paths[i].Load()
		if path == nil || (path.domain == domain && path.key == key) {
			if path != next {
				site.paths[i].Store(next)
			}
			return
		}
	}
	// Rotate only on a miss. Racing fills may evict one another, but a
	// reader always sees one immutable, independently validated descriptor.
	index := (site.next.Add(1) - 1) % uint32(len(site.paths))
	site.paths[index].Store(next)
}

var nextVerbCallSite atomic.Uint32

// NewVerbCallSite returns a new call-site identity.
func NewVerbCallSite() *VerbCallSite {
	return &VerbCallSite{slot: nextVerbCallSite.Add(1) & (verbSiteSlots - 1)}
}

// verbSiteRecord is a copy of tx.verbResolve[key], taken when the txn's
// verbResolveGen was gen, for the last lookup made from site.
type verbSiteRecord struct {
	site  *VerbCallSite
	gen   uint64
	key   verbResolveKey
	local verbResolveEntry
}

var verbSitePool = sync.Pool{New: func() any { return new([verbSiteSlots]verbSiteRecord) }}

func (tx *StoreTxn) releaseVerbSites() {
	if sites := tx.verbSites; sites != nil {
		tx.verbSites = nil
		clear(sites[:])
		verbSitePool.Put(sites)
	}
}

// CallTarget holds one dispatch result within the current slice. Resolving it
// does not read the verb's owner.
type CallTarget struct {
	Verb    VerbView
	Definer types.ObjID
}

// ResolveCallAt distinguishes an invalid receiver (eligible for obj_proto)
// from a valid receiver with no executable match. Fill the caller's target
// in place on success to avoid copying the entire verb view on every call.
func (tx *StoreTxn) ResolveCallAt(site *VerbCallSite, objID types.ObjID, name string, result *CallTarget) types.ErrorCode {
	if !tx.Valid(objID) {
		return types.E_INVIND
	}
	verb, definer, err := tx.findCallableVerbAt(site, objID, name)
	if err != nil {
		return types.E_VERBNF
	}
	verb.viewInto(&result.Verb)
	result.Definer = definer
	return types.E_NONE
}

// FindCallableVerbAt is FindCallableVerb for a lookup made from site.
func (tx *StoreTxn) FindCallableVerbAt(site *VerbCallSite, objID types.ObjID, verbName string) (VerbView, types.ObjID, error) {
	verb, definer, err := tx.findCallableVerbAt(site, objID, verbName)
	if err != nil {
		return VerbView{}, definer, err
	}
	return verb.View(), definer, nil
}

func (tx *StoreTxn) findCallableVerbAt(site *VerbCallSite, objID types.ObjID, verbName string) (*Verb, types.ObjID, error) {
	return tx.findVerbAt(site, verbResolveKey{objID: objID, name: verbName, requireExecute: true})
}

// markedVerb handles only the no-work case of lookupVerbDispatchMemo.
// A changed shape clock or a transition to precise marks needs the full
// proof. The caller has already checked the site generation and memo domain.
func (tx *StoreTxn) markedVerb(local *verbResolveEntry) *Verb {
	if local.verb == nil || local.memo == nil || local.memoSeen < verbMemoNoted || tx.verbMemoDisabled || tx.liveMutated ||
		(local.memoSeen < verbMemoReplayed && (len(tx.owned) != 0 || tx.overlapsHold)) {
		return nil
	}
	last := tx.store.dispatch.shapeChangeTS.Load()
	if last != local.provenAt && (last > tx.readTS || last > local.memo.checkedThrough.Load()) {
		return nil
	}
	return local.verb
}

// MarkedCall returns the code identity and definer only when this exact
// call has already acquired all its dependencies. It cannot introduce a
// speculative read. Parent calls use the defining object as the lookup key.
func (tx *StoreTxn) MarkedCall(site *VerbCallSite, id types.ObjID, name string, parent bool) (sourcekey.Key, types.ObjID, bool) {
	if site != nil && tx.verbSites != nil && tx.diag == nil && (tx.meta == nil || tx.meta.replayReads == nil) &&
		(parent || tx.sawValid(id)) {
		key := verbResolveKey{objID: id, name: name, requireExecute: true, parentOnly: parent}
		record := tx.verbSite(site, key)
		if record.site == site && record.gen == tx.verbResolveGen && record.key == key && tx.verbMemoActive(key) {
			if v := tx.markedVerb(&record.local); v != nil {
				return v.codeKey, record.local.definer, true
			}
		}
		// The first transaction to see a new path has the original walk,
		// not a shared memo. Its exact scans are already in the read set.
		if local := tx.verbResolve[key]; local.walk != nil && local.verb != nil && tx.verbMemoActive(key) &&
			!tx.verbMemoDisabled && !tx.liveMutated && tx.verbStepsCurrent(local.walk.steps) {
			return local.verb.codeKey, local.definer, true
		}
	}
	return sourcekey.Key{}, types.ObjNothing, false
}

func (tx *StoreTxn) verbSite(site *VerbCallSite, key verbResolveKey) *verbSiteRecord {
	record := &tx.verbSites[site.slot]
	if record.site == site && record.gen == tx.verbResolveGen && record.key != key {
		return &tx.verbSites[site.slot^(verbSiteSlots/2)]
	}
	return record
}

func (tx *StoreTxn) findVerbAt(site *VerbCallSite, key verbResolveKey) (*Verb, types.ObjID, error) {
	if site == nil || tx.live() {
		return tx.findVerbByKey(key)
	}
	if tx.verbSites == nil {
		tx.verbSites = verbSitePool.Get().(*[verbSiteSlots]verbSiteRecord)
	}
	record := tx.verbSite(site, key)
	if record.site == site && record.gen == tx.verbResolveGen && record.key == key && tx.verbMemoActive(key) {
		if v := tx.markedVerb(&record.local); v != nil {
			return v, record.local.definer, nil
		}
		// findVerb would find record.local, a memo record, in tx.verbResolve,
		// skip its walk-record branch and consult the memo with it.
		verb, definer, local, err, hit := tx.lookupVerbDispatchMemo(key, record.local)
		if hit {
			record.local, record.gen = local, tx.verbResolveGen
			return verb, definer, err
		}
		return tx.resolveVerbByWalk(key, true)
	}
	if tx.store != nil && tx.verbMemoActive(key) {
		// Another instruction, or this one before a second site took its
		// slot, may already have resolved the key in this transaction.
		local := tx.verbResolve[key]
		known := local.memo != nil
		if known {
			if v := tx.markedVerb(&local); v != nil {
				*record = verbSiteRecord{site: site, gen: tx.verbResolveGen, key: key, local: local}
				return v, local.definer, nil
			}
		} else if local.walk == nil {
			for i := range site.paths {
				path := site.paths[i].Load()
				if path != nil && path.domain == tx.store.dispatchDomain && path.key == key {
					// A different slice must acquire its own marks.
					local.memo = path.memo
					break
				}
			}
		}
		if local.memo != nil {
			if verb, definer, next, err, ok := tx.lookupVerbDispatchMemo(key, local); ok {
				if known {
					site.remember(tx.store.dispatchDomain, key, next.memo)
				}
				*record = verbSiteRecord{site: site, gen: tx.verbResolveGen, key: key, local: next}
				return verb, definer, err
			}
			if known {
				return tx.resolveVerbByWalk(key, true)
			}
		}
	}
	verb, definer, err := tx.findVerbByKey(key)
	if local, ok := tx.verbResolve[key]; ok && local.memo != nil {
		site.remember(tx.store.dispatchDomain, key, local.memo)
		*record = verbSiteRecord{site: site, gen: tx.verbResolveGen, key: key, local: local}
	}
	return verb, definer, err
}
