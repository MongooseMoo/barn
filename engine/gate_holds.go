package engine

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/internal/commitgate"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
	"github.com/MongooseMoo/barn/vm"
)

var sliceGatePool = sync.Pool{New: func() any { return new(sliceGate) }}

// sliceGate is one task slice's hold on the store's exclusive commit gate. A
// slice takes it when it can no longer afford to lose a commit and gives it
// back once that attempt's commit is decided.
type sliceGate struct {
	grant *commitgate.Grant // nil while the gate is not held
	// seq is the store's number for grant (Store.ExclusiveGrantSeq), valid
	// while grant is held.
	seq uint64
	// everHeld records that the slice held the gate at some point, for the
	// slow-slice log.
	everHeld bool
	// holds, when set, records each hold under key (the task verb and the
	// hold's cause), timed from heldSince.
	holds     *gateHoldStats
	key       gateHolderKey
	heldSince time.Time
	// tracked: diagnostics tracking was on when the slice began. Only then
	// does a hold take the tracked gate and record detail, whose key adds
	// the builtin.
	tracked bool
	// machine is the slice's VM, set at launch while tracked, so a hold can
	// count the ticks run under it.
	machine *vm.VM
	// detail is the current tracked hold's record; never set when untracked.
	detail *holdDetail
}

// holdDetail is what tracking records of one exclusive hold: its holder (the
// commitgate label requests queued behind it see; never written after the
// acquire), the VM's tick count when it was taken (or the attempt's starting
// ticks for a gate taken before the attempt ran), the acquire wait and what
// was in front of it.
type holdDetail struct {
	key            GateHolder
	ticksAtAcquire int64
	wait           time.Duration
	ahead          commitgate.Ahead
}

// GateHolder names the task verb that held the exclusive commit gate and why
// the slice took it: the verb that called an irreversible builtin
// ("#123:verb") and, for a tracked hold, that builtin, or one of the
// escalation causes below with no builtin.
type GateHolder struct {
	This    types.ObjID
	Verb    string
	Cause   string
	Builtin string
}

// label is how a holder appears to the requests queued behind it.
func (h GateHolder) label() string {
	if h.Builtin != "" {
		return fmt.Sprintf("#%d:%s by %s %s()", h.This, h.Verb, h.Cause, h.Builtin)
	}
	return fmt.Sprintf("#%d:%s by %s", h.This, h.Verb, h.Cause)
}

const (
	gateCauseRetryBudget   = "retry budget spent"
	gateCauseNotRestorable = "no restorable state"
	gateCauseWastedWork    = "wasted work"
)

// GateHold is the cumulative exclusive commit gate hold of one task verb and
// cause. Count, Total and Max are the holds and their durations, always
// counted. Holds of slices that began with diagnostics tracking on are rows of
// their own, also keyed by Builtin, and count the rest (Tracked is their
// number): Ticks sums the VM ticks the slices ran while holding.
// Wait, WaitMax and WaitHist (buckets bounded by dbstore.WallBoundsNS) are the
// acquire waits before each hold; DepthSum and DepthMax the queued requests
// ahead at each acquire; Ahead names who was in front (the exclusive owner and
// exclusive requests queued ahead, by label, "(unlabeled)" for an untracked
// one or the store's own checkpoint snapshot, plus "shared" for shared owners
// or requests), the first maxGateAhead labels, the rest (and requests past
// the gate's bounded look at its queue) counted in OtherAhead.
type GateHold struct {
	GateHolder
	Count      int64
	Total, Max time.Duration
	Tracked    int64
	Ticks      int64
	Wait       time.Duration
	WaitMax    time.Duration
	WaitHist   dbstore.WallHist
	DepthSum   int64
	DepthMax   int
	Ahead      []GateAheadCount
	OtherAhead int64
	// ahead is what Ahead is made from when reported, so recording a hold
	// formats nothing.
	ahead []gateAheadCount
}

// GateAheadCount counts the acquires that found Label in front of them.
type GateAheadCount struct {
	Label string
	N     int64
}

// gateAheadKind says what a gateAheadKey names.
type gateAheadKind uint8

const (
	aheadHolder gateAheadKind = iota
	aheadUnlabeled
	aheadShared
)

// gateAheadKey is who was in front of an acquire, unrendered: a labelled
// exclusive holder or request, an unlabeled one, or shared ones.
type gateAheadKey struct {
	kind   gateAheadKind
	holder GateHolder
}

func (k gateAheadKey) label() string {
	switch k.kind {
	case aheadHolder:
		return k.holder.label()
	case aheadShared:
		return "shared"
	default:
		return "(unlabeled)"
	}
}

type gateAheadCount struct {
	key gateAheadKey
	n   int64
}

// aheadKeyFor names an exclusive requester from its commitgate label: a
// tracked task slice's *GateHolder (its holdDetail's key, never written after
// the acquire), or nil for an untracked slice or the store's own.
func aheadKeyFor(label any) gateAheadKey {
	if h, ok := label.(*GateHolder); ok && h != nil {
		return gateAheadKey{kind: aheadHolder, holder: *h}
	}
	return gateAheadKey{kind: aheadUnlabeled}
}

// maxGateAhead bounds the labels GateHold.Ahead names; maxGateHolders bounds
// the holders counted separately, the rest counting into one overflow holder.
const (
	maxGateAhead   = 8
	maxGateHolders = 512
)

// gateHoldStats accumulates exclusive gate holds. It is touched only when a
// slice releases a gate it held. Untracked holds are keyed by task verb and
// cause only (holds), as they were before tracking existed: a fourth key
// field costs every release a string hash and compare. Tracked holds are also
// split by builtin (tracked).
type gateHoldStats struct {
	mu      sync.Mutex
	holds   map[gateHolderKey]*GateHold
	tracked map[GateHolder]*GateHold
}

// gateHolderKey is GateHolder without its builtin.
type gateHolderKey struct {
	This  types.ObjID
	Verb  string
	Cause string
}

// observe records an untracked hold under its task verb and cause.
func (h *gateHoldStats) observe(key gateHolderKey, held time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	entry := h.holds[key]
	if entry == nil {
		entry = holdEntryLocked(&h.holds, key, gateHolderKey{This: types.ObjNothing, Verb: "(other holders)"}, func(k gateHolderKey) GateHolder {
			return GateHolder{This: k.This, Verb: k.Verb, Cause: k.Cause}
		})
	}
	entry.count(held)
}

// observeTracked records a tracked hold with its detail. Who was ahead is
// collected before the lock and rendered only when reported.
func (h *gateHoldStats) observeTracked(held time.Duration, d *holdDetail, ticks int64) {
	// The owner, at most MaxAheadLabels queued exclusive requests, and shared.
	var keys [commitgate.MaxAheadLabels + 2]gateAheadKey
	n := 0
	a := &d.ahead
	if a.HolderExclusive {
		keys[n], n = aheadKeyFor(a.Holder), n+1
	} else if a.SharedOwners > 0 {
		keys[n], n = gateAheadKey{kind: aheadShared}, n+1
	}
	for _, label := range a.Exclusive {
		keys[n], n = aheadKeyFor(label), n+1
	}
	if a.Shared > 0 {
		keys[n], n = gateAheadKey{kind: aheadShared}, n+1
	}
	other := int64(a.ExclusiveMore + a.Unscanned)
	h.mu.Lock()
	defer h.mu.Unlock()
	entry := holdEntryLocked(&h.tracked, d.key, GateHolder{This: types.ObjNothing, Verb: "(other holders)"}, func(k GateHolder) GateHolder { return k })
	entry.count(held)
	entry.Tracked++
	entry.Ticks += max(ticks, 0)
	entry.Wait += d.wait
	entry.WaitMax = max(entry.WaitMax, d.wait)
	entry.WaitHist.Add(int64(d.wait))
	entry.DepthSum += int64(a.Depth)
	entry.DepthMax = max(entry.DepthMax, a.Depth)
	entry.OtherAhead += other
	for _, k := range keys[:n] {
		entry.addAhead(k)
	}
}

// holdEntryLocked returns key's entry in *m, or overflow's once
// maxGateHolders holders are counted there; holder names a new entry. The
// caller holds gateHoldStats.mu.
func holdEntryLocked[K comparable](m *map[K]*GateHold, key, overflow K, holder func(K) GateHolder) *GateHold {
	entry := (*m)[key]
	if entry != nil {
		return entry
	}
	if len(*m) >= maxGateHolders {
		key = overflow
		if entry = (*m)[key]; entry != nil {
			return entry
		}
	}
	entry = &GateHold{GateHolder: holder(key)}
	if *m == nil {
		*m = make(map[K]*GateHold)
	}
	(*m)[key] = entry
	return entry
}

func (g *GateHold) count(held time.Duration) {
	g.Count++
	g.Total += held
	g.Max = max(g.Max, held)
}

func (g *GateHold) addAhead(key gateAheadKey) {
	for i := range g.ahead {
		if g.ahead[i].key == key {
			g.ahead[i].n++
			return
		}
	}
	if len(g.ahead) >= maxGateAhead {
		g.OtherAhead++
		return
	}
	g.ahead = append(g.ahead, gateAheadCount{key: key, n: 1})
}

// ResetGateHolds forgets the holds recorded so far, starting a new window.
func (s *Runtime) ResetGateHolds() {
	s.gateHolds.mu.Lock()
	s.gateHolds.holds, s.gateHolds.tracked = nil, nil
	s.gateHolds.mu.Unlock()
}

// GateHolds returns the cumulative exclusive commit gate holds taken by task
// slices, one entry per task verb and cause (and builtin, for tracked holds),
// largest total first.
func (s *Runtime) GateHolds() []GateHold {
	s.gateHolds.mu.Lock()
	out := make([]GateHold, 0, len(s.gateHolds.holds)+len(s.gateHolds.tracked))
	for _, entry := range s.gateHolds.holds {
		out = append(out, *entry)
	}
	for _, entry := range s.gateHolds.tracked {
		copied := *entry
		copied.ahead = slices.Clone(entry.ahead)
		out = append(out, copied)
	}
	s.gateHolds.mu.Unlock()
	for i := range out {
		h := &out[i]
		h.Ahead = nil
		for _, a := range h.ahead {
			h.Ahead = append(h.Ahead, GateAheadCount{Label: a.key.label(), N: a.n})
		}
		h.ahead = nil
		slices.SortFunc(h.Ahead, func(a, b GateAheadCount) int {
			return cmp.Or(cmp.Compare(b.N, a.N), cmp.Compare(a.Label, b.Label))
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Total != out[j].Total {
			return out[i].Total > out[j].Total
		}
		if out[i].This != out[j].This {
			return out[i].This < out[j].This
		}
		if out[i].Verb != out[j].Verb {
			return out[i].Verb < out[j].Verb
		}
		if out[i].Cause != out[j].Cause {
			return out[i].Cause < out[j].Cause
		}
		return out[i].Builtin < out[j].Builtin
	})
	return out
}

func (g *sliceGate) held() bool { return g.grant != nil }

// heldSeq is the number of the grant held now, or 0.
func (g *sliceGate) heldSeq() uint64 {
	if g.grant == nil {
		return 0
	}
	return g.seq
}

// Tick bases for acquire: gateTicksFromVM counts a hold's ticks from the slice
// VM's ticks at the acquire; gateTicksAtLaunch from the VM's ticks when the
// attempt launches (attach), for a gate taken before the attempt runs.
const (
	gateTicksFromVM   = -1
	gateTicksAtLaunch = -2
)

// attach records, while tracked, the VM an attempt runs on, after its ticks
// are set for the attempt, so a hold can count the ticks run under it.
func (g *sliceGate) attach(machine *vm.VM) {
	if !g.tracked {
		return
	}
	g.machine = machine
	if g.detail != nil && g.detail.ticksAtAcquire == gateTicksAtLaunch {
		g.detail.ticksAtAcquire = machine.Ticks
	}
}

// acquire takes the gate and reports how long that took, whether or not it
// succeeded. The hold is recorded under cause and, while tracked, builtin (the
// irreversible builtin that made the slice take it, or empty), with its ticks
// counted from the slice VM's ticks now (gateTicksFromVM) or at the attempt's
// launch (gateTicksAtLaunch).
func (g *sliceGate) acquire(ctx context.Context, store *dbstore.Store, cause, builtin string, baseTicks int64) (time.Duration, error) {
	var detail *holdDetail
	var grant *commitgate.Grant
	var err error
	waitStart := time.Now()
	if g.tracked {
		// The record is the commitgate label too: requests queued behind this
		// one see the hold as it was taken, rendered only if reported.
		detail = &holdDetail{key: GateHolder{This: g.key.This, Verb: g.key.Verb, Cause: cause, Builtin: builtin}, ticksAtAcquire: baseTicks}
		grant, err = store.AcquireExclusiveTracked(ctx, &detail.key)
	} else {
		grant, err = store.AcquireExclusive(ctx)
	}
	wait := time.Since(waitStart)
	if err != nil {
		return wait, err
	}
	g.key.Cause = cause
	g.grant = grant
	g.seq = store.ExclusiveGrantSeq()
	g.everHeld = true
	g.heldSince = time.Now()
	if detail != nil {
		g.detail = detail
		detail.wait, detail.ahead = wait, grant.Ahead()
		if baseTicks == gateTicksFromVM {
			detail.ticksAtAcquire = 0
			if g.machine != nil {
				detail.ticksAtAcquire = g.machine.Ticks
			}
		}
	}
	return wait, nil
}

// renewUnderGate is the irreversible-effect boundary once gate is held: it
// binds ctx's transaction to the hold, validates every read so far, publishes
// the writes so far and moves ctx onto a fresh transaction under the hold
// (StoreTxn.CommitAndRenewCarryingReads). On failure ctx keeps its
// transaction. A write publication hands off created forks. Even a read-only
// success releases earlier effects before the irreversible operation proceeds.
func (s *Runtime) renewUnderGate(ctx *task.Context, st *task.State, gate *sliceGate) (publishedWrites bool, errCode types.ErrorCode) {
	gate.bind(ctx.StoreTxn)
	next, publishedWrites, errCode := ctx.StoreTxn.CommitAndRenewCarryingReads()
	if errCode != types.E_NONE {
		return false, errCode
	}
	ctx.StoreTxn = next
	if publishedWrites {
		st.CreatedForks = nil
	}
	builtins.FlushPendingEffects(s.session.NewExecution(ctx, st))
	return publishedWrites, types.E_NONE
}

// bind lets txn commit under this slice's own exclusive hold, where taking
// the shared gate would deadlock.
func (g *sliceGate) bind(txn *dbstore.StoreTxn) {
	txn.BindExclusiveGrant(g.grant)
}

// release hands the gate back and re-arms the shared gate on txn. It does
// nothing when the gate is not held.
func (g *sliceGate) release(txn *dbstore.StoreTxn) {
	if g.grant == nil {
		return
	}
	txn.ClearCommitGateExemption()
	g.drop()
}

// drop hands the gate back without touching any transaction.
func (g *sliceGate) drop() {
	if g.grant == nil {
		return
	}
	g.grant.Release()
	g.grant = nil
	d := g.detail
	if d == nil {
		// Untracked: detail was never set, so nothing to clear.
		if g.holds != nil {
			g.holds.observe(g.key, time.Since(g.heldSince))
		}
		return
	}
	g.detail = nil
	if g.holds == nil {
		return
	}
	var ticks int64
	if g.machine != nil && d.ticksAtAcquire >= 0 {
		ticks = g.machine.Ticks - d.ticksAtAcquire
	}
	g.holds.observeTracked(time.Since(g.heldSince), d, ticks)
}
