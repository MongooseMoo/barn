package builtins

import (
	"reflect"
	"sync/atomic"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/compiler"
	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/internal/mooprof"
	taskpkg "github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// Execution carries the language-visible task state together with the runtime
// services required for one builtin call. The VM constructs it explicitly for
// production dispatch; tests of pure builtins can use Session.NewExecution
// with a nil Task and callbacks.
type Execution struct {
	*taskpkg.Context
	Task     *taskpkg.State
	Registry *Registry
	Session  *Session
	PushEval func(*bytecode.Program) types.Result
	PushPass func([]types.Value) types.Result
	// PushProtectedVerb runs the executable #0 wrapper named by the string
	// value on the calling VM, resolving it from the call site held in the slot
	// (one per builtin). found is false, with nothing pushed, when #0 has no
	// such callable verb.
	PushProtectedVerb    func(name types.Value, site *atomic.Value, args []types.Value) (result types.Result, found bool)
	PushMoveLifecycle    func(MoveLifecycleRequest) types.Result
	PushRecycleLifecycle func(RecycleLifecycleRequest) types.Result
	PushInitialize       func(types.Value, []types.Value, string) types.Result
	CollectAnonymousRefs func(map[types.ObjID]struct{})
	PendingFinalizations func() []types.Value
	// ReleaseFinalizable records a value whose holder let it go, as a
	// variable's old value is recorded, so the deferred collector rechecks the
	// anonymous objects and WAIFs it references. Nil outside a VM.
	ReleaseFinalizable func(types.Value)
	// CanSuspend reports that a FlowSuspend returned now is honored: the call
	// runs on the task's root VM, which the runtime saves and later resumes.
	CanSuspend bool
	// ExternalIO is installed only by a root VM that can checkpoint the
	// continuation. SplitIO tells that VM that a prefix actually committed.
	ExternalIO interface{ BeginExternalIO(string) bool }
	SplitIO    bool
	// ProfileParent supplies the caller's live frames and sampling baselines
	// when a builtin starts a nested execution.
	ProfileParent mooprof.Parent

	// collectingOrphan marks one runtime-owned anonymous recycle call.
	collectingOrphan bool
	memo             *resultMemo
	memoProgram      *bytecode.Program
	memoPC           int
}

// NewExecution binds task state and an optional concrete task to this session.
func (s *Session) NewExecution(ctx *taskpkg.Context, task *taskpkg.State) *Execution {
	execution := &Execution{Context: ctx, Task: task, Registry: s.registry, Session: s}
	execution.ensureStoreTxn()
	return execution
}

// Rebind points a reused Execution at the current task state. Callers that
// issue many builtin calls from one VM keep a single Execution (and its
// service closures) alive instead of allocating one per call.
func (ctx *Execution) Rebind(taskCtx *taskpkg.Context, task *taskpkg.State) {
	if ctx.Context != taskCtx || ctx.Task != task || taskCtx == nil {
		ctx.memo = nil
		ctx.SetBuiltinSite(nil, 0)
	}
	ctx.Context = taskCtx
	ctx.Task = task
	ctx.ensureStoreTxn()
}

func (ctx *Execution) ensureStoreTxn() {
	if ctx != nil && ctx.Context != nil && ctx.StoreTxn == nil && ctx.Store != nil {
		ctx.StoreTxn = ctx.Store.DirectTxn()
	}
}

// BuiltinFunc is a function type for builtin functions.
type BuiltinFunc func(ctx *Execution, args []types.Value) types.Result

// VerbCallerFunc is a callback for calling verbs on objects
// Returns the result of calling the verb, or E_VERBNF if verb not found
type VerbCallerFunc func(objID types.ObjID, verbName string, args []types.Value, ctx *Execution) types.Result

// builtinEntry is the per-builtin dispatch record. It is stored once in the
// id-indexed entries slice so CallByID resolves a builtin with a single bounds
// check + slice index instead of two map lookups. It carries the raw
// (un-wrapped) function plus its argument signature so the dispatch path can
// validate args inline, without routing through a per-call validation closure.
type builtinEntry struct {
	name   string
	bfName types.Value // "bf_" + name, the #0 wrapper verb of a protected call
	id     int         // index in Registry.entries; keys protectedSet.byID
	fn     BuiltinFunc // builtin plus replay-safety marker; validation stays inline
	sig    Signature
	// optionSig is sig.optionSignature(), used while sig.optionEnabled; nil
	// when sig names no runtime option.
	optionSig *Signature
	// countOnly is set when the signature bounds only the argument count (no
	// position types, no variadic type, no option signature), so a call is
	// validated by comparing len(args) with MinArgs and MaxArgs.
	countOnly   bool
	visibility  Visibility
	lineSync    bool
	determinism Determinism
	effect      EffectPolicy
	boundary    Boundary
	repeatable  bool // see Descriptor.Repeatable
	frameless   bool // see Descriptor.Frameless
	memoize     bool
	nativeEqual bool
	unaryValue  func(types.Value) (types.Value, bool)
	info        types.Value
	optionInfo  types.Value
	// protectedSite is the VM's call site for the bf_ wrapper, filled on the
	// first redirected call (see Execution.PushProtectedVerb).
	protectedSite atomic.Value
}

// Registry holds all registered builtin functions
type Registry struct {
	// entries is indexed by builtin ID; CallByID/CallByName/NeedsLineSyncByID
	// resolve through it with one slice index, no hashing.
	entries []*builtinEntry
	// funcs maps name -> the validation-wrapping closure. Kept for Get/Has and
	// call_function(), which call the returned fn directly and so must retain
	// the same arg-validation behavior the closure provided.
	funcs    map[string]BuiltinFunc
	nameToID map[string]int

	functionInfoList    types.Value
	functionInfoOptions []functionInfoOption

	sourceCompiler *compiler.Compiler
	verbCodeCache  [256][4]atomic.Pointer[verbCodeCacheEntry]
}

// NewRegistry constructs Barn's default base registry. VM clients contribute
// their descriptors using NewRegistryFromDescriptors before creating sessions.
func NewRegistry() *Registry {
	r, err := NewRegistryFromDescriptors(config.DefaultCapabilities(), Descriptors())
	if err != nil {
		panic(err)
	}
	return r
}

// install is used only while constructing a validated immutable registry.
func (r *Registry) install(d Descriptor) {
	name, fn := d.Name, d.Implementation

	invoke := fn
	if d.Effect == Irreversible {
		invoke = func(ctx *Execution, args []types.Value) types.Result {
			// The first irreversible effect of an attempt is the runtime's last
			// chance to re-run the task instead of letting a later commit
			// conflict surface as an uncatchable error. If it asks to stop,
			// return without performing the effect; the VM unwinds and runTask
			// re-runs the task.
			if !beginIrreversible(ctx, name) {
				return abortedAttempt()
			}
			return fn(ctx, args)
		}
	}
	entry := &builtinEntry{
		name:        name,
		bfName:      types.NewStr("bf_" + name),
		fn:          invoke,
		lineSync:    d.LineSync,
		visibility:  d.Visibility,
		determinism: d.Determinism,
		effect:      d.Effect,
		boundary:    d.Boundary,
		repeatable:  (d.Repeatable || d.Determinism == Pure) && !d.Effect.external() && !d.LineSync,
	}

	entry.frameless = entry.repeatable && d.Frameless

	// The validation-wrapping closure is preserved ONLY in the funcs map, for
	// Get()/Has(), which expose or check the stored function directly. The
	// hot CallByID/CallByName path uses entry.fn + inline validation instead, so
	// it never pays for the closure indirection.
	entry.sig = cloneSignature(d.Signature)
	entry.optionSig = entry.sig.optionSignature()
	entry.countOnly = len(entry.sig.ArgTypes) == 0 && entry.sig.VariadicType == nil && entry.optionSig == nil
	// Bind the scalar implementation only to the actual native function and
	// its original argument type. A descriptor can replace a function while
	// retaining its name or ID.
	if d.Effect == Transactional && !entry.lineSync && entry.sig.MinArgs == 1 && len(entry.sig.ArgTypes) > 0 {
		for _, native := range unaryValues {
			if native.argType == entry.sig.ArgTypes[0] && reflect.ValueOf(native.fn).Pointer() == reflect.ValueOf(fn).Pointer() {
				entry.unaryValue = native.value
			}
		}
	}
	// Cheap native scalar operations such as abs and typeof take less work
	// than a cache probe. Float math uses the same entries on both paths.
	if entry.repeatable && !d.skipMemo && ((d.Determinism == Pure && entry.unaryValue == nil) ||
		(d.memoImplementation != nil && reflect.ValueOf(d.memoImplementation).Pointer() == reflect.ValueOf(fn).Pointer())) {
		entry.memoize = true
		entry.nativeEqual = reflect.ValueOf(fn).Pointer() == reflect.ValueOf(builtinEqual).Pointer()
	}
	stored := func(ctx *Execution, args []types.Value) types.Result {
		sig := entry.signature(ctx)
		if code, index, expectedType := validateFunctionArgs(sig, args); code != types.E_NONE {
			return functionArgError(entry.name, *sig, args, code, index, expectedType)
		}
		return entry.implementation(ctx, len(args))(ctx, args)
	}

	id := len(r.entries)
	entry.id = id
	r.entries = append(r.entries, entry)
	r.funcs[name] = stored
	r.nameToID[name] = id
}

// protectedByID projects a by-name protected set onto the current builtin-ID
// immutable layout (see protectedSet).
func (r *Registry) protectedByID(flags map[string]bool) []bool {
	if len(flags) == 0 {
		return nil
	}
	byID := make([]bool, len(r.entries))
	for name := range flags {
		if !flags[name] {
			continue
		}
		if id, ok := r.nameToID[name]; ok {
			byID[id] = true
		}
	}
	return byID
}

// Compiler returns the source compiler bound to this immutable builtin layout.
func (r *Registry) Compiler() *compiler.Compiler {
	return r.sourceCompiler
}

// NeedsLineSyncByID reports whether a builtin must see VM frame line numbers
// flushed into the task activation stack before it runs.
func (r *Registry) NeedsLineSyncByID(id int) bool {
	if id < 0 || id >= len(r.entries) || r.entries[id] == nil {
		return false
	}
	return r.entries[id].lineSync
}

// GetID returns the ID for a builtin function name
func (r *Registry) GetID(name string) (int, bool) {
	id, ok := r.nameToID[name]
	return id, ok
}

// lookupID resolves a MOO builtin name, with an exact lookup for canonical names.
func (r *Registry) lookupID(name string) (int, bool) {
	if id, ok := r.nameToID[name]; ok {
		return id, true
	}
	folded := types.FoldASCII(name)
	if folded == name {
		return 0, false
	}
	id, ok := r.nameToID[folded]
	return id, ok
}

// CallByIDWithExecution calls a builtin with explicitly supplied runtime services.
func (s *Session) CallByIDWithExecution(id int, ctx *Execution, args []types.Value) types.Result {
	r := s.registry
	if id < 0 || id >= len(r.entries) || r.entries[id] == nil {
		return types.Err(types.E_VERBNF)
	}
	if ctx == nil || ctx.Registry != r || ctx.Session != s {
		return types.Err(types.E_INVARG)
	}
	ctx.ensureStoreTxn()
	return s.dispatch(r.entries[id], ctx, args)
}

// ReadyBuiltin returns the implementation CallByIDWithExecution would run for
// this call when it would run it at once: no protected redirect is offered, no
// replay tape is recording or playing, and the arguments pass validation. It
// returns nil for every other call, which then goes through
// CallByIDWithExecution. Calling the returned function is the whole call;
// skipping the layers between saves the VM two copies of the Result.
func (s *Session) ReadyBuiltin(id int, ctx *Execution, args []types.Value) BuiltinFunc {
	r := s.registry
	if id < 0 || id >= len(r.entries) || ctx == nil || ctx.Registry != r || ctx.Session != s {
		return nil
	}
	e := r.entries[id]
	if e == nil {
		return nil
	}
	ctx.ensureStoreTxn()
	if s.offersRedirect(e, ctx) || (ctx.Context != nil && ctx.ReplayTape != nil) {
		return nil
	}
	if e.countOnly {
		// validateFunctionArgs on such a signature compares the count only.
		if n := int64(len(args)); n < e.sig.MinArgs || (e.sig.MaxArgs >= 0 && n > e.sig.MaxArgs) {
			return nil
		}
	} else if code, _, _ := validateFunctionArgs(e.signature(ctx), args); code != types.E_NONE {
		return nil
	}
	return e.implementation(ctx, len(args))
}

// RepeatableByID reports whether a call of builtin id may be made and then
// discarded and made again (Descriptor.Repeatable).
func (r *Registry) RepeatableByID(id int) bool {
	return id >= 0 && id < len(r.entries) && r.entries[id] != nil && r.entries[id].repeatable
}

// FramelessByID reports whether a call of builtin id may be made for a verb
// that has no activation frame (Descriptor.Frameless).
func (r *Registry) FramelessByID(id int) bool {
	return id >= 0 && id < len(r.entries) && r.entries[id] != nil && r.entries[id].frameless
}

// RepeatableCall is a repeatable builtin admitted for a run of calls with one
// argument count. The redirect, replay and arity tests ReadyBuiltin makes on
// every call are made once, by Session.AdmitRepeatable: nothing the calls do
// can change their answers.
type RepeatableCall struct {
	fn       BuiltinFunc
	unary    func(types.Value) (types.Value, bool)
	site     *memoSite
	sig      *Signature
	anyTypes bool // the signature admits any type in every position
}

// AdmitRepeatable admits calls of repeatable builtin id with argc arguments by
// ctx. It answers false when CallByIDWithExecution would not run such a call
// at once, or would refuse its argument count.
func (s *Session) AdmitRepeatable(id, argc int, ctx *Execution) (RepeatableCall, bool) {
	r := s.registry
	if !r.RepeatableByID(id) || ctx == nil || ctx.Context == nil || ctx.Registry != r || ctx.Session != s || ctx.ReplayTape != nil {
		return RepeatableCall{}, false
	}
	e := r.entries[id]
	sig := e.signature(ctx)
	if s.offersRedirect(e, ctx) || int64(argc) < sig.MinArgs || (sig.MaxArgs >= 0 && int64(argc) > sig.MaxArgs) {
		return RepeatableCall{}, false
	}
	call := RepeatableCall{fn: e.fn, sig: sig, anyTypes: sig.VariadicType == nil}
	for _, t := range sig.ArgTypes {
		call.anyTypes = call.anyTypes && t == argAny
	}
	call.site = e.admitMemo(ctx, argc, true)
	if argc == 1 && call.site == nil {
		call.unary = e.unaryValue
	}
	return call, true
}

// DirectUnary returns the native scalar implementation, if selected. The VM
// can pass a register value directly. A declined input still goes through Call
// for validation and numeric promotion.
func (c *RepeatableCall) DirectUnary() func(types.Value) (types.Value, bool) {
	return c.unary
}

// Call makes one admitted call. It answers false for every outcome other than
// an ordinary value; the caller then makes the call through regular dispatch,
// which reports that outcome.
func (c *RepeatableCall) Call(ctx *Execution, args []types.Value) (types.Value, bool) {
	site := c.site
	if site != nil && len(args) == 1 && site.entry.unaryValue != nil && (args[0].Type() == types.TYPE_FLOAT || c.anyTypes) {
		value, ok := site.entry.callUnary(ctx.memo, site, args[0])
		if site.skip != 0 {
			c.unary, c.site = site.entry.unaryValue, nil
		}
		return value, ok
	}
	if !c.anyTypes {
		if code, _, _ := validateFunctionArgs(c.sig, args); code != types.E_NONE {
			return types.None, false
		}
	}
	fn := c.fn
	if site != nil {
		fn = site.implementation()
	}
	result := fn(ctx, args)
	if site != nil && site.skip != 0 {
		if len(args) == 1 {
			c.unary = site.entry.unaryValue
		}
		c.site = nil
	}
	if result.Flow != types.FlowNormal || result.Val.IsNone() || ctx.ConflictRetryRequested {
		return types.None, false
	}
	return result.Val, true
}

// CallByNameWithExecution calls a named builtin with explicit runtime services.
func (s *Session) CallByNameWithExecution(name string, ctx *Execution, args []types.Value) (types.Result, bool) {
	r := s.registry
	id, ok := r.lookupID(name)
	if !ok {
		return types.Result{}, false
	}
	if ctx == nil || ctx.Registry != r || ctx.Session != s {
		return types.Err(types.E_INVARG), true
	}
	ctx.ensureStoreTxn()
	return s.dispatch(r.entries[id], ctx, args), true
}

// dispatch runs a builtin, first giving ToastStunt's protected-builtin
// redirection a chance to intercept the call, then validating arguments inline.
//
// Order is load-bearing and matches the pre-refactor behavior: the protected
// redirect is evaluated BEFORE argument validation, so a redirected call passes
// the raw args to #0:bf_<name> unvalidated. Only when the call falls through to
// the real builtin do we run the same arg-count/type checks the registration
// closure performs, including the structured E_ARGS/E_TYPE results.
func (s *Session) dispatch(e *builtinEntry, ctx *Execution, args []types.Value) types.Result {
	if s.offersRedirect(e, ctx) {
		if redirect, ok := s.maybeProtectedRedirect(e, ctx, args); ok {
			return redirect
		}
	}
	sig := e.signature(ctx)
	if code, index, expectedType := validateFunctionArgs(sig, args); code != types.E_NONE {
		return functionArgError(e.name, *sig, args, code, index, expectedType)
	}
	if ctx != nil && ctx.Context != nil && ctx.ReplayTape != nil {
		tape := ctx.ReplayTape
		if e.effect.external() {
			tape.Refuse("effectful builtin")
			if tape.Playback {
				return types.Err(types.E_INVARG)
			}
		} else if e.determinism == Ambient {
			if tape.Playback {
				return tape.Next(e.name, args)
			}
			result := e.fn(ctx, args)
			tape.Record(e.name, args, result)
			return result
		}
	}
	return e.implementation(ctx, len(args))(ctx, args)
}

// signature is the signature e admits for a call by ctx: the option signature
// while its runtime option is on, otherwise the registered one.
func (e *builtinEntry) signature(ctx *Execution) *Signature {
	if e.optionSig != nil && ctx != nil && e.sig.optionEnabled(&ctx.RuntimeOptions) {
		return e.optionSig
	}
	return &e.sig
}

// offersRedirect reports whether dispatch offers a call of e by ctx to
// maybeProtectedRedirect. The redirect applies only to a protected builtin
// called from a verb whose `this` is not #0 (the bf_ wrapper itself, or any #0
// verb, runs the real builtin).
func (s *Session) offersRedirect(e *builtinEntry, ctx *Execution) bool {
	return ctx != nil && s.offersRedirectForTask(e, ctx.Context)
}

// offersRedirectForTask is offersRedirect for the task running ctx. The
// protection flag is read as that task sees it: a task that
// reloaded the flags before committing its $server_options writes sees its own
// set (ServerOptions.ProtectedBuiltins) until commit publishes it. It is read
// first because it is false for nearly every call.
func (s *Session) offersRedirectForTask(e *builtinEntry, ctx *taskpkg.Context) bool {
	if ctx == nil {
		return false
	}
	var protected bool
	if view := ctx.ServerOptions; view != nil && view.ProtectedBuiltins != nil {
		protected = view.ProtectedBuiltins[e.name]
	} else {
		protected = s.isProtectedEntry(e)
	}
	return protected && !isNumberedSystemReceiver(ctx.ThisObj, ctx.ThisValue)
}

// The VM can use a prototype or class for lookup while keeping the actual
// receiver separately. Only the actual numbered receiver identifies #0.
func isNumberedSystemReceiver(lookup types.ObjID, receiver types.Value) bool {
	if receiver.IsNone() {
		return lookup == 0
	}
	return receiver.Type() == types.TYPE_OBJ && receiver.ID() == 0
}

// TryUnaryValue handles context-free native calls with a single ordinary
// argument. Potential redirects and all other signatures use regular dispatch.
func (s *Session) TryUnaryValue(id int, program *bytecode.Program, ctx *taskpkg.Context, arg types.Value) (types.Value, bool) {
	if !s.registry.sourceCompiler.Accepts(program) {
		return types.None, false
	}
	return s.TryValidatedUnaryValue(id, ctx, arg)
}

// TryValidatedUnaryValue is for callers that have already checked that this
// session's compiler accepts the program supplying id.
func (s *Session) TryValidatedUnaryValue(id int, ctx *taskpkg.Context, arg types.Value) (types.Value, bool) {
	return s.TryUnaryWithExecution(id, ctx, arg, nil)
}

// TryUnaryWithExecution lets the VM share results with ordinary dispatch.
func (s *Session) TryUnaryWithExecution(id int, ctx *taskpkg.Context, arg types.Value, execution *Execution) (types.Value, bool) {
	r := s.registry
	if id < 0 || id >= len(r.entries) || ctx == nil {
		return types.None, false
	}
	entry := r.entries[id]
	if entry == nil || entry.unaryValue == nil || s.offersRedirectForTask(entry, ctx) ||
		(entry.determinism != Pure && ctx.ReplayTape != nil) {
		return types.None, false
	}
	if entry.memoize && execution != nil && execution.Context == ctx && execution.Session == s && (arg.Type() == types.TYPE_FLOAT || entry.sig.ArgTypes[0] == argAny) {
		if site := entry.admitMemo(execution, 1, false); site != nil {
			return entry.callUnary(execution.memo, site, arg)
		}
	}
	return entry.unaryValue(arg)
}

// HasUnaryValue is the cheap opcode filter. Unary dispatch still checks
// program compatibility and task-specific redirection.
func (s *Session) HasUnaryValue(id byte) bool {
	if s == nil || int(id) >= len(s.registry.entries) {
		return false
	}
	entry := s.registry.entries[id]
	return entry != nil && entry.unaryValue != nil
}

// MayRedirectByID reports whether a call of builtin id made now by ctx may be
// handed to #0:bf_<name> instead of running the builtin: true whenever dispatch
// would try the redirect, whether or not the wrapper verb exists.
func (s *Session) MayRedirectByID(id int, ctx *Execution) bool {
	r := s.registry
	if id < 0 || id >= len(r.entries) || r.entries[id] == nil {
		return false
	}
	return s.offersRedirect(r.entries[id], ctx)
}

// maybeProtectedRedirect implements ToastStunt's protected-builtin dispatch.
// When the builtin is protected and is being called from a verb whose `this`
// is not #0, the call is redirected to `#0:bf_<name>(@args)`:
//   - if that verb exists, its result (return or raise) becomes the call result;
//   - if it does not exist, a wizard caller falls through to the real builtin
//     (ok=false) and a non-wizard caller gets E_PERM.
//
// Returns (result, true) when the call was handled by the redirect path, or
// (_, false) when the caller should run the real builtin normally. dispatch,
// its only caller, has already established that the call is protected and not
// made from #0.
func (s *Session) maybeProtectedRedirect(e *builtinEntry, ctx *Execution, args []types.Value) (types.Result, bool) {
	if ctx.Store == nil {
		return types.Result{}, false
	}
	if ctx.PushProtectedVerb != nil {
		// The VM resolves #0:bf_<name> from this builtin's own call site, so a
		// repeated protected call reuses its lookup record and compiled program
		// as an OP_CALL_VERB site does.
		if result, found := ctx.PushProtectedVerb(e.bfName, &e.protectedSite, args); found {
			return result, true
		}
	} else if _, _, err := findCallableVerbForRead(ctx, types.ObjID(0), e.bfName.Str()); err == nil {
		// #0:bf_<name> exists: run it and use its outcome (return or raise).
		return s.CallVerb(types.ObjID(0), e.bfName.Str(), append([]types.Value(nil), args...), ctx), true
	}
	// No wrapper verb: wizards fall through to the real builtin, others denied.
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM), true
	}
	return types.Result{}, false
}

// Get retrieves a builtin function by name
// Returns (function, true) if found, (nil, false) if not found
func (r *Registry) Get(name string) (BuiltinFunc, bool) {
	fn, ok := r.funcs[name]
	return fn, ok
}

// IsReplayAmbient reports whether the selected registry admits a taped result.
func (r *Registry) IsReplayAmbient(name string) bool {
	id, ok := r.nameToID[name]
	if !ok {
		return false
	}
	entry := r.entries[id]
	return entry.determinism == Ambient && !entry.effect.external()
}

// splitsSlice reports whether the named builtin commits its slice's work so far
// and runs outside it (SplitSlice). A label that names no builtin does not.
func (r *Registry) splitsSlice(name string) bool {
	if r == nil {
		return false
	}
	id, ok := r.nameToID[name]
	return ok && r.entries[id].boundary == SplitSlice
}

// NameByID returns the name of the builtin with ID id, or "" when there is none.
func (r *Registry) NameByID(id int) string {
	if id < 0 || id >= len(r.entries) || r.entries[id] == nil {
		return ""
	}
	return r.entries[id].name
}

// Has checks if a builtin function is registered
func (r *Registry) Has(name string) bool {
	_, ok := r.funcs[name]
	return ok
}

// CallVerb calls a verb on an object using the registered verb caller
// Returns E_VERBNF if no verb caller is set or if the verb is not found
func (s *Session) CallVerb(objID types.ObjID, verbName string, args []types.Value, ctx *Execution) types.Result {
	if s.host.VerbCaller == nil {
		return types.Err(types.E_VERBNF)
	}
	return s.host.VerbCaller(objID, verbName, args, ctx)
}
