package builtins

import (
	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/types"
)

const memoSlots = 4

// memoWarmup is how many calls in a row a site makes directly before it gets
// a cache. Most calls in the game come from sites that run a few times per
// task, and finding and probing a cache for each cost more than its hits saved.
const memoWarmup = 32

// One small FIFO per execution. A hit can come from a different call site,
// a dynamic call, or a previous loop iteration. It never depends on the PC.
// Limit both the number of retained results and their MOO value sizes.
type resultMemo struct {
	entries [memoSlots]memoEntry
	next    int
	options memoOptions
	sites   [16]memoSlot
}

type memoEntry struct {
	fn     *builtinEntry
	args   [4]types.Value
	argc   int
	result types.Value
}

// Task-local overrides can change without publishing a new session snapshot.
// Compare the effective limits, including changes to the same pending object.
type memoOptions struct {
	promote                          bool
	stringLimit, listLimit, mapLimit int
}

// Only the admission decision is site-specific. Calls still share results
// across sites. The VM supplies the offset immediately after the argument
// count, including for dynamic calls. Host calls have no program.
type memoSite struct {
	entry      *builtinEntry
	cached     BuiltinFunc
	debt, skip uint8
}

// memoSlot is the place of the call sites that share one table index. The
// latest of them holds it. site is nil until that site has warmed up.
type memoSlot struct {
	program *bytecode.Program
	pc      int
	entry   *builtinEntry
	calls   uint8
	site    *memoSite
}

// SetBuiltinSite identifies where the VM is about to dispatch a builtin.
func (ctx *Execution) SetBuiltinSite(program *bytecode.Program, pc int) {
	ctx.memoProgram, ctx.memoPC = program, pc
}

// site returns the current call's site, or nil while it is warming up. A batch
// is one admission for many calls and needs no warmup. An evicted site is
// replaced by pointer, so already admitted calls can keep using their own
// counters for the remainder of the batch.
func (m *resultMemo) site(ctx *Execution, e *builtinEntry, batch bool) *memoSite {
	s := &m.sites[(ctx.memoPC+e.id)&(len(m.sites)-1)]
	if s.entry != e || s.pc != ctx.memoPC || s.program != ctx.memoProgram {
		*s = memoSlot{program: ctx.memoProgram, pc: ctx.memoPC, entry: e}
	}
	if s.site == nil {
		if !batch && s.calls < memoWarmup {
			s.calls++
			return nil
		}
		s.site = &memoSite{entry: e}
	}
	return s.site
}

func (ctx *Execution) results() *resultMemo {
	if ctx == nil || ctx.Context == nil || ctx.Session == nil || ctx.Registry == nil || ctx.ReplayTape != nil || ctx.ConflictRetryRequested {
		return nil
	}
	if ctx.memo == nil {
		ctx.memo = new(resultMemo)
		ctx.memo.checkOptions(ctx)
	}
	return ctx.memo
}

// A hit on native math pays for less probing than a hit that saves a full
// builtin call. Allow two full rotations for warming up and cap the credit
// so a formerly hot site reacts to changing inputs.
func (s *memoSite) hit() {
	if s.entry.unaryValue != nil && s.entry.sig.ArgTypes[0] == int64(types.TYPE_FLOAT) {
		s.debt -= min(s.debt, 1)
	} else {
		s.debt -= min(s.debt, 4)
	}
}

// Fill one window, then probe without replacing anything for the next.
// Otherwise two interleaved sites can keep evicting one another's inputs
// before the recurring site gets a single hit.
func (s *memoSite) miss() bool {
	s.debt++
	if s.debt == 2*memoSlots {
		s.debt = 0
		s.skip = 255
		return false
	}
	return s.debt <= memoSlots
}

func (s *memoSite) bypass() bool {
	if s.skip == 0 {
		return false
	}
	s.skip--
	return true
}

func (m *resultMemo) checkOptions(ctx *Execution) {
	opts := pendingServerOptions(ctx.Context)
	if opts == nil {
		opts = ctx.Session.runtime.serverOptions.Load()
	}
	key := memoOptions{ctx.RuntimeOptions.PromoteNumbers, opts.MaxStringConcat, opts.MaxListValueBytes, opts.MaxMapValueBytes}
	if m.options != key {
		clear(m.entries[:])
		m.next = 0
		m.options = key
	}
}

func (m *resultMemo) lookup(fn *builtinEntry, args []types.Value) (types.Value, bool) {
	// Check all shared values before walking any collection. Two large lists
	// can share a long prefix even when the next slot is an exact hit.
next:
	for i := range m.entries {
		e := &m.entries[i]
		if e.fn != fn || e.argc != len(args) {
			continue
		}
		for j, v := range args {
			if v != e.args[j] {
				continue next
			}
		}
		return e.result, true
	}
	return m.lookupContents(fn, args)
}

func (m *resultMemo) lookupContents(fn *builtinEntry, args []types.Value) (types.Value, bool) {
next:
	for i := range m.entries {
		e := &m.entries[i]
		if e.fn != fn || e.argc != len(args) {
			continue
		}
		for j, v := range args {
			// Shared storage is common. For independently constructed
			// values require exact tags, bits, string bytes and map order.
			old := e.args[j]
			if v != old && !v.Identical(old) {
				continue next
			}
		}
		return e.result, true
	}
	return types.None, false
}

func (m *resultMemo) remember(fn *builtinEntry, args []types.Value, value types.Value) {
	if value.IsNone() || value.IsUnbound() || value.MayHoldFinalizable() {
		return
	}
	// Unary operations can return the original storage without building a
	// result. Leave those slots free and count the call toward bypass.
	if len(args) == 1 && value.SharesStorage(args[0]) {
		return
	}
	// Do not introduce GC roots for anonymous objects or WAIFs, even via
	// an argument whose result is a scalar.
	remaining := 16*1024 - types.ValueBytes(value)
	for _, v := range args {
		if remaining < 0 || v.IsNone() || v.IsUnbound() || v.MayHoldFinalizable() {
			return
		}
		remaining -= types.ValueBytes(v)
	}
	if remaining < 0 {
		return
	}
	m.put(fn, args, value)
}

func (m *resultMemo) put(fn *builtinEntry, args []types.Value, value types.Value) {
	e := &m.entries[m.next]
	*e = memoEntry{fn: fn, argc: len(args), result: value}
	copy(e.args[:], args)
	m.next = (m.next + 1) % len(m.entries)
}

// Install beneath validation, protection and replay. The direct function
// remains available to dispatch even after the cache is installed.
func (e *builtinEntry) implementation(ctx *Execution, argc int) BuiltinFunc {
	site := e.admitMemo(ctx, argc, false)
	if site == nil {
		return e.fn
	}
	return site.implementation()
}

func (e *builtinEntry) admitMemo(ctx *Execution, argc int, batch bool) *memoSite {
	if !e.memoize || argc > len(memoEntry{}.args) {
		return nil
	}
	m := ctx.results()
	if m == nil {
		return nil
	}
	site := m.site(ctx, e, batch)
	if site == nil || site.bypass() {
		return nil
	}
	return site
}

// Bind the body itself once. Returning a method value would put a wrapper
// copying the full Result between ReadyBuiltin and every hit.
func (site *memoSite) implementation() BuiltinFunc {
	if site.cached != nil {
		return site.cached
	}
	e := site.entry
	site.cached = func(ctx *Execution, args []types.Value) types.Result {
		// strictEqual already caches successful self-comparisons on the list.
		// Let that proof handle reuse, and let this site learn to call directly.
		// Never infer equality from shared storage (a list can contain NaN).
		if e.nativeEqual && args[0].Type() == types.TYPE_LIST && args[0].SharesStorage(args[1]) {
			site.miss()
			return e.fn(ctx, args)
		}
		m := ctx.memo
		m.checkOptions(ctx)
		if v, ok := m.lookup(e, args); ok {
			site.hit()
			return types.Ok(v)
		}
		admit := site.miss()
		result := e.fn(ctx, args)
		if admit && result.Flow == types.FlowNormal && !ctx.ConflictRetryRequested {
			m.remember(e, args, result.Val)
		}
		return result
	}
	return site.cached
}

func (e *builtinEntry) callUnary(m *resultMemo, site *memoSite, arg types.Value) (types.Value, bool) {
	// Compare the register directly. Native floats are fully keyed by their
	// bits. Only collections and strings can need a second, deep comparison.
	for i := range m.entries {
		p := &m.entries[i]
		if p.fn == e && p.argc == 1 && p.args[0] == arg {
			site.hit()
			return p.result, true
		}
	}
	args := []types.Value{arg}
	if arg.Type() != types.TYPE_FLOAT {
		if v, ok := m.lookupContents(e, args); ok {
			site.hit()
			return v, true
		}
	}
	admit := site.miss()
	v, ok := e.unaryValue(arg)
	if ok && admit {
		if arg.Type() == types.TYPE_FLOAT && v.Type() == types.TYPE_FLOAT {
			m.put(e, args, v)
		} else {
			m.remember(e, args, v)
		}
	}
	return v, ok
}
