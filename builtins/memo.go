package builtins

import "github.com/MongooseMoo/barn/types"

// One small FIFO per execution. A hit can come from a different call site,
// a dynamic call, or a previous loop iteration. It never depends on the PC.
// Limit both the number of retained results and their MOO value sizes.
type resultMemo struct {
	entries [4]memoEntry
	next    int
	options memoOptions
	misses  []uint8 // indexed by registry ID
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

// After two full rotations with no hits for a builtin, let the counter
// wrap before sampling again. A stream of unique keys then pays only a
// counter increment, and does not evict other builtins' hot entries.
func (ctx *Execution) results(fn *builtinEntry) *resultMemo {
	if ctx == nil || ctx.Context == nil || ctx.Session == nil || ctx.Registry == nil || ctx.ReplayTape != nil || ctx.ConflictRetryRequested {
		return nil
	}
	m := ctx.memo
	if m == nil || fn.id >= len(m.misses) {
		m = &resultMemo{misses: make([]uint8, max(fn.id+1, len(ctx.Registry.entries)))}
		ctx.memo = m
		m.checkOptions(ctx)
	}
	m.misses[fn.id]++
	if m.misses[fn.id] > uint8(2*len(m.entries)) {
		return nil
	}
	return m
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
		m.misses[fn.id] = 0
		return e.result, true
	}
	return types.None, false
}

func (m *resultMemo) remember(fn *builtinEntry, args []types.Value, value types.Value) {
	if value.IsNone() || value.IsUnbound() || value.MayHoldFinalizable() {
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

// Install beneath validation, protection and replay, so those checks always
// run even when the implementation does not.
func (e *builtinEntry) memoized(fn BuiltinFunc) BuiltinFunc {
	return func(ctx *Execution, args []types.Value) types.Result {
		if len(args) > len(memoEntry{}.args) {
			return fn(ctx, args)
		}
		m := ctx.results(e)
		if m == nil {
			return fn(ctx, args)
		}
		m.checkOptions(ctx)
		if v, ok := m.lookup(e, args); ok {
			return types.Ok(v)
		}
		result := fn(ctx, args)
		if result.Flow == types.FlowNormal && !ctx.ConflictRetryRequested {
			m.remember(e, args, result.Val)
		}
		return result
	}
}

func (e *builtinEntry) callUnary(ctx *Execution, arg types.Value) (types.Value, bool) {
	if arg.Type() != types.TYPE_FLOAT {
		return e.unaryValue(arg)
	}
	m := ctx.results(e)
	if m == nil {
		return e.unaryValue(arg)
	}
	// A native FLOAT -> FLOAT call has no quota or promotion dependency.
	// Probe the same entries directly. Exact scalar equality suffices here.
	for i := range m.entries {
		p := &m.entries[i]
		if p.fn == e && p.argc == 1 && p.args[0] == arg {
			m.misses[e.id] = 0
			return p.result, true
		}
	}
	v, ok := e.unaryValue(arg)
	if ok {
		m.put(e, []types.Value{arg}, v)
	}
	return v, ok
}
