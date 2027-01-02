package builtins

import (
	"math"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// ============================================================================
// STRING AND VALUE LIMIT CHECKING
// ============================================================================

// MinListValueBytesLimit is Toast MIN_LIST_VALUE_BYTES_LIMIT: load_server_options()
// raises a smaller positive max_list_value_bytes to it.
const MinListValueBytesLimit = 1021

// Each session caches its server options, matching ToastStunt's
// _server_int_option_cache. load_server_options() updates the current session.
const (
	defaultMaxStringConcat   = 64537861
	defaultMaxListValueBytes = 64537861
	defaultMaxMapValueBytes  = 64537861
	defaultMaxQueuedOutput   = 65536
	// MaxQueuedInput and MaxLineBytes are Toast's MAX_QUEUED_INPUT and
	// MAX_LINE_BYTES, which the server's connection readers enforce.
	MaxQueuedInput            = 65536
	MaxLineBytes              = 5242880
	defaultFgTicks            = 60000
	defaultBgTicks            = 30000
	defaultFgSeconds          = 5
	defaultBgSeconds          = 3
	defaultMaxStackDepth      = 50
	defaultMaxCryptBcryptCost = 14
	defaultMaxCryptSHARounds  = 1_000_000
	minStringConcatLimit      = 1021
	minListValueBytesLimit    = MinListValueBytesLimit
	minMapValueBytesLimit     = 1021
	minQueuedOutputLimit      = 2048
	maxStringConcatLimit      = math.MaxInt32 - minStringConcatLimit
	maxListValueBytesLimit    = math.MaxInt32 - minListValueBytesLimit
	maxMapValueBytesLimit     = math.MaxInt32 - minMapValueBytesLimit
)

// IncludeRTVars reports the cached include_rt_vars flag, disabled by default.
func (r *Session) IncludeRTVars(ctx *task.Context) bool {
	if snapshot := pendingServerOptions(ctx); snapshot != nil {
		return snapshot.IncludeRTVars
	}
	return r.runtime.serverOptions.Load().IncludeRTVars
}

// MaxConcatCatchable reports the cached max_concat_catchable flag, false by
// default (Toast SVO_MAX_CONCAT_CATCHABLE, server.h).
func (r *Session) MaxConcatCatchable(ctx *task.Context) bool {
	if snapshot := pendingServerOptions(ctx); snapshot != nil {
		return snapshot.MaxConcatCatchable
	}
	return r.runtime.serverOptions.Load().MaxConcatCatchable
}

// SecondsAbortResult is what a task that ran out of seconds ends with. The VM
// does not let a handler catch it: the task ends and #0:handle_task_timeout is
// told "seconds".
func SecondsAbortResult() types.Result {
	return types.Result{Flow: types.FlowException, Error: types.E_MAXREC, Reason: types.ExceptionReasonSecondsBudget, Val: types.NewStr("E_MAXREC: seconds limit exceeded")}
}

// SpaceResult is Toast's make_space_pack(): a value past a size limit raises
// E_QUOTA when max_concat_catchable is true, and otherwise aborts the task as
// out of seconds.
func (r *Session) SpaceResult(ctx *task.Context) types.Result {
	if r.MaxConcatCatchable(ctx) {
		return types.Err(types.E_QUOTA)
	}
	return SecondsAbortResult()
}

// spaceResult is SpaceResult for the task running ctx.
func (ctx *Execution) spaceResult() types.Result {
	return ctx.Session.SpaceResult(ctx.Context)
}

// GetMaxStringConcat returns the cached max_string_concat limit.
// Returns -1 if not set (use default from Context).
func (r *Session) GetMaxStringConcat() int {
	return r.runtime.serverOptions.Load().MaxStringConcat
}

func (r *Session) GetCryptWorkLimits() (int, int) {
	options := r.runtime.serverOptions.Load()
	return options.MaxCryptBcryptCost, options.MaxCryptSHARounds
}

// TaskLimits returns the tick and seconds limits a task takes as it starts or
// resumes running, read from $server_options through txn at that moment, as
// Toast's run_interpreter does (execute.cc:3268-3275): fg_/bg_ticks and
// fg_/bg_seconds through server_int_option (a non-INT value, FLOAT included,
// reads as the default), then setup_task_execution_limits' floors of 100 ticks
// and 1 second. Direct reads track published images, so changes apply without
// load_server_options(). A nil txn reads the defaults.
func TaskLimits(txn *dbstore.StoreTxn, background bool) (int64, float64) {
	ticksName, secondsName := "fg_ticks", "fg_seconds"
	ticks, seconds := int32(defaultFgTicks), int32(defaultFgSeconds)
	if background {
		ticksName, secondsName = "bg_ticks", "bg_seconds"
		ticks, seconds = defaultBgTicks, defaultBgSeconds
	}
	ticks = serverIntOptionIn(txn, ticksName, ticks)
	seconds = serverIntOptionIn(txn, secondsName, seconds)
	return int64(max(ticks, 100)), float64(max(seconds, 1))
}

func (r *Session) GetMaxStackDepth(store *dbstore.Store) int {
	if store != nil {
		depth := serverIntOptionIn(store.DirectTxn(), "max_stack_depth", defaultMaxStackDepth)
		return max(int(depth), defaultMaxStackDepth)
	}

	return max(r.runtime.serverOptions.Load().MaxStackDepth, defaultMaxStackDepth)
}

// QueuedTaskLimit reads the current programmer's override before the server option.
func QueuedTaskLimit(txn *dbstore.StoreTxn, programmer types.ObjID) int32 {
	if txn == nil {
		return -1
	}
	if prop, err := txn.FindProperty(programmer, "queued_task_limit"); err == types.E_NONE && prop.Value.Type() == types.TYPE_INT {
		if limit := int32(prop.Value.Int()); limit >= 0 {
			return limit
		}
	}
	return serverIntOptionIn(txn, "queued_task_limit", -1)
}

func findDefinedProperty(objID types.ObjID, name string, store *dbstore.Store) (dbstore.PropertyView, bool) {
	prop, ok, err := store.DefinedProperty(objID, name)
	if err != types.E_NONE || !ok {
		return dbstore.PropertyView{}, false
	}
	return prop, true
}

type propertyReader func(types.ObjID, string) (dbstore.PropertyView, bool)

func (r *Session) cacheServerOptionsDefaults() {
	snapshot := defaultServerOptionsSnapshot()
	r.runtime.serverOptions.Store(&snapshot)
}

func defaultServerOptionsSnapshot() task.PendingServerOptions {
	return task.PendingServerOptions{
		MaxStringConcat:    defaultMaxStringConcat,
		MaxListValueBytes:  defaultMaxListValueBytes,
		MaxMapValueBytes:   defaultMaxMapValueBytes,
		MaxQueuedOutput:    defaultMaxQueuedOutput,
		MaxStackDepth:      defaultMaxStackDepth,
		MaxCryptBcryptCost: defaultMaxCryptBcryptCost,
		MaxCryptSHARounds:  defaultMaxCryptSHARounds,
	}
}

func (r *Session) applyServerOptionsSnapshot(snapshot *task.PendingServerOptions) {
	if snapshot == nil {
		r.cacheServerOptionsDefaults()
		return
	}
	// Publish a private copy. Task-local snapshots and protected builtin state
	// are owned by their separate publication paths.
	published := *snapshot
	published.ProtectedBuiltins = nil
	r.runtime.serverOptions.Store(&published)
}

func collectServerOptions(findProperty propertyReader, findDefined propertyReader) task.PendingServerOptions {
	// Reset to defaults on every load, matching Toast's cache refresh behavior.
	snapshot := defaultServerOptionsSnapshot()

	if findProperty == nil || findDefined == nil {
		return snapshot
	}

	// Look up the server_options property on #0 (searching inheritance chain)
	serverOptsProp, ok := findProperty(0, "server_options")
	if !ok {
		return snapshot // No server_options property
	}

	// The property value should be an object reference
	serverOptsRef := serverOptsProp.Value
	if serverOptsRef.Type() != types.TYPE_OBJ {
		return snapshot // server_options is not an object
	}

	// Get the actual server_options object ID
	serverOptsID := serverOptsRef.Obj()
	if prop, ok := findDefined(serverOptsID, "include_rt_vars"); ok {
		snapshot.IncludeRTVars = prop.Value.Truthy()
		snapshot.Loaded++
	}
	if prop, ok := findDefined(serverOptsID, "max_concat_catchable"); ok {
		snapshot.MaxConcatCatchable = prop.Value.Truthy()
		snapshot.Loaded++
	}

	if prop, ok := findDefined(serverOptsID, "max_queued_output"); ok {
		if prop.Value.Type() == types.TYPE_INT {
			// The cached server option is a signed 32-bit value even when
			// MOO integers are wider; clamp only after that conversion.
			value := int64(int32(prop.Value.Int()))
			if value > 0 && value < minQueuedOutputLimit {
				value = minQueuedOutputLimit
			}
			snapshot.MaxQueuedOutput = value
			snapshot.Loaded++
		}
	}

	// Read max_string_concat (searching inheritance chain)
	if prop, ok := findDefined(serverOptsID, "max_string_concat"); ok {
		if prop.Value.Type() == types.TYPE_INT {
			snapshot.MaxStringConcat = canonicalizeLimit(prop.Value.Int(), minStringConcatLimit, maxStringConcatLimit)
			snapshot.Loaded++
		}
	}

	// Read max_list_value_bytes
	if prop, ok := findDefined(serverOptsID, "max_list_value_bytes"); ok {
		if prop.Value.Type() == types.TYPE_INT {
			snapshot.MaxListValueBytes = canonicalizeLimit(prop.Value.Int(), minListValueBytesLimit, maxListValueBytesLimit)
			snapshot.Loaded++
		}
	}

	// Read max_map_value_bytes
	if prop, ok := findDefined(serverOptsID, "max_map_value_bytes"); ok {
		if prop.Value.Type() == types.TYPE_INT {
			snapshot.MaxMapValueBytes = canonicalizeLimit(prop.Value.Int(), minMapValueBytesLimit, maxMapValueBytesLimit)
			snapshot.Loaded++
		}
	}

	if prop, ok := findDefined(serverOptsID, "max_stack_depth"); ok {
		if prop.Value.Type() == types.TYPE_INT {
			if depth := int(int32(prop.Value.Int())); depth > 0 {
				snapshot.MaxStackDepth = depth
				snapshot.Loaded++
			}
		}
	}
	if prop, ok := findDefined(serverOptsID, "max_crypt_bcrypt_cost"); ok {
		if prop.Value.Type() == types.TYPE_INT && prop.Value.Int() >= 4 && prop.Value.Int() <= 31 {
			snapshot.MaxCryptBcryptCost = int(prop.Value.Int())
			snapshot.Loaded++
		}
	}
	if prop, ok := findDefined(serverOptsID, "max_crypt_sha_rounds"); ok {
		if prop.Value.Type() == types.TYPE_INT && prop.Value.Int() >= shaCryptRoundsMin && prop.Value.Int() <= shaCryptRoundsMax {
			snapshot.MaxCryptSHARounds = int(prop.Value.Int())
			snapshot.Loaded++
		}
	}

	return snapshot
}

func (r *Session) loadServerOptions(findProperty propertyReader, findDefined propertyReader) int {
	snapshot := collectServerOptions(findProperty, findDefined)
	r.applyServerOptionsSnapshot(&snapshot)
	return snapshot.Loaded
}

// LoadServerOptionsFromStore reads limits from $server_options object and caches them,
// and the protected-builtin flags with them: Toast's load_server_options() starts
// with load_server_protect_function_flags() (functions.cc), and every startup
// (server, emergency mode, barn eval, offline-checkpoint) runs it before any verb.
// This is called at startup and when no task transaction is active.
// Returns the number of options successfully loaded.
func (r *Session) LoadServerOptionsFromStore(store *dbstore.Store) int {
	r.LoadProtectedBuiltinsFromStore(store)
	if store == nil {
		return r.loadServerOptions(nil, nil)
	}
	return r.loadServerOptions(
		func(objID types.ObjID, name string) (dbstore.PropertyView, bool) {
			prop, err := store.DirectTxn().FindProperty(objID, name)
			if err != types.E_NONE {
				return dbstore.PropertyView{}, false
			}
			return prop, true
		},
		func(objID types.ObjID, name string) (dbstore.PropertyView, bool) {
			return findDefinedProperty(objID, name, store)
		},
	)
}

// LoadServerOptionsForTask reads limits through the active task view so
// same-task updates to $server_options take effect before the task commits.
func (r *Session) LoadServerOptionsForTask(ctx *Execution) int {
	if ctx == nil {
		return r.loadServerOptions(nil, nil)
	}
	snapshot := collectServerOptions(
		func(objID types.ObjID, name string) (dbstore.PropertyView, bool) {
			prop, err := findPropertyForRead(ctx, objID, name)
			if err != types.E_NONE {
				return dbstore.PropertyView{}, false
			}
			return prop, true
		},
		func(objID types.ObjID, name string) (dbstore.PropertyView, bool) {
			prop, ok, err := localPropertyForRead(ctx, objID, name)
			if err != types.E_NONE || !ok || !prop.Defined {
				return dbstore.PropertyView{}, false
			}
			return prop, true
		},
	)
	if ctx.StoreTxn.HasWrites() || pendingServerOptions(ctx.Context) != nil {
		// The new limits came from uncommitted writes, so other tasks must not
		// see them yet; the loading task does, at once, through its own view.
		// Once a reload has been deferred, every later reload in the task is
		// deferred too, even if the task has since undone all its writes
		// (deleting a property it added leaves no staged write): applying it
		// at once would be overwritten when the earlier snapshot flushes.
		deferServerOptions(ctx, &snapshot)
		return snapshot.Loaded
	}
	r.applyServerOptionsSnapshot(&snapshot)
	ctx.MaxStringConcat = snapshot.MaxStringConcat
	return snapshot.Loaded
}

// maxStringConcatFor is GetMaxStringConcat as seen by the task running ctx.
func (r *Session) maxStringConcatFor(ctx *task.Context) int {
	if view := pendingServerOptions(ctx); view != nil {
		return view.MaxStringConcat
	}
	return r.GetMaxStringConcat()
}

func (r *Session) maxQueuedOutputFor(ctx *task.Context) int64 {
	if view := pendingServerOptions(ctx); view != nil {
		return view.MaxQueuedOutput
	}
	return r.runtime.serverOptions.Load().MaxQueuedOutput
}

func canonicalizeLimit(raw int64, min, max int) int {
	// Toast converts the MOO integer to a signed C int before clamping.
	value := int(int32(raw))
	if value > 0 && value < min {
		return min
	}
	if value <= 0 || value > max {
		return max
	}
	return value
}

// UpdateContextLimits updates a Context with current cached limits from load_server_options().
// This should be called by string-producing builtins before creating output.
// If no cached limit is set, the context's default limit is used.
func (r *Session) UpdateContextLimits(ctx *task.Context) {
	cachedLimit := r.maxStringConcatFor(ctx)
	if cachedLimit > 0 {
		ctx.MaxStringConcat = cachedLimit
	}
}

// ============================================================================
// VALUE_BYTES() BUILTIN AND HELPERS
// ============================================================================

// builtinValueBytes implements the value_bytes(value) builtin.
// Returns the size in bytes of any MOO value.
func builtinValueBytes(ctx *Execution, args []types.Value) types.Result {
	value := args[0]
	size := readTxn(ctx).ValueBytes(value)
	return types.Ok(types.NewInt(int64(size)))
}

// ValueBytes calculates the byte size of a MOO value.
// This matches Toast's value_bytes() algorithm from src/utils.cc.
// Toast uses sizeof(Var) = 16 bytes as the base size for all values.
// The canonical implementation lives in the types package so list values can
// cache their own size incrementally (O(1) append accounting); this wrapper
// preserves the existing builtins.ValueBytes call sites.
func ValueBytes(v types.Value) int {
	return types.ValueBytes(v)
}

// GetMaxListValueBytes returns the cached max_list_value_bytes limit.
// Returns the currently cached effective limit.
func (r *Session) GetMaxListValueBytes() int {
	return r.runtime.serverOptions.Load().MaxListValueBytes
}

// GetMaxMapValueBytes returns the cached max_map_value_bytes limit.
// Returns the currently cached effective limit.
func (r *Session) GetMaxMapValueBytes() int {
	return r.runtime.serverOptions.Load().MaxMapValueBytes
}

// ListValueLimitForTask is the max_list_value_bytes limit CheckListLimitForTask
// applies to ctx's task: a value of more bytes than that is E_QUOTA. Zero or
// less means no limit.
func (r *Session) ListValueLimitForTask(ctx *task.Context) int {
	if pending := pendingServerOptions(ctx); pending != nil {
		return pending.MaxListValueBytes
	}
	return r.GetMaxListValueBytes()
}

// CheckListLimitForTask returns E_QUOTA when list has more bytes than the
// task's max_list_value_bytes limit (Toast: value_bytes(r) <= limit passes).
func (r *Session) CheckListLimitForTask(ctx *task.Context, list types.Value) types.ErrorCode {
	limit := r.ListValueLimitForTask(ctx)
	if limit > 0 && !ValueBytesWithinForTask(ctx, list, limit) {
		return types.E_QUOTA
	}
	return types.E_NONE
}

// MapValueLimitForTask is the max_map_value_bytes limit CheckMapLimitForTask
// applies to ctx's task: a map of more bytes than that is E_QUOTA. Zero or less
// means no limit.
func (r *Session) MapValueLimitForTask(ctx *task.Context) int {
	if pending := pendingServerOptions(ctx); pending != nil {
		return pending.MaxMapValueBytes
	}
	return r.GetMaxMapValueBytes()
}

// CheckMapLimitForTask checks a map against the task's pending server options,
// falling back to the currently cached max_map_value_bytes limit.
func (r *Session) CheckMapLimitForTask(ctx *task.Context, m types.Value) types.ErrorCode {
	limit := r.MapValueLimitForTask(ctx)
	if limit > 0 && !ValueBytesWithinForTask(ctx, m, limit) {
		return types.E_QUOTA
	}
	return types.E_NONE
}

// CheckEditLimitForTask checks a single list insertion (index None) or an
// indexed assignment against the same pending options as a full check.
func (r *Session) CheckEditLimitForTask(ctx *task.Context, base, result, index, added types.Value) types.ErrorCode {
	var limit int
	if result.Type() == types.TYPE_MAP {
		limit = r.MapValueLimitForTask(ctx)
	} else {
		limit = r.ListValueLimitForTask(ctx)
	}
	if limit <= 0 {
		return types.E_NONE
	}
	if ctx != nil && ctx.StoreTxn != nil && result.CouldHoldFinalizable() {
		if !ctx.StoreTxn.EditedValueBytesWithin(base, result, index, added, limit) {
			return types.E_QUOTA
		}
	} else if types.ValueBytes(result) > limit {
		return types.E_QUOTA
	}
	return types.E_NONE
}

// ValueBytesForTask measures quotas in the same snapshot as the task's reads.
func ValueBytesForTask(ctx *task.Context, value types.Value) int {
	if ctx != nil {
		return ctx.StoreTxn.ValueBytes(value)
	}
	return types.ValueBytes(value)
}

// ValueBytesWithinForTask checks value against limit in the task's snapshot
// without registering whole-image WAIF dependencies when within the ceiling.
func ValueBytesWithinForTask(ctx *task.Context, value types.Value, limit int) bool {
	if limit <= 0 {
		return true
	}
	if ctx != nil && ctx.StoreTxn != nil {
		return ctx.StoreTxn.ValueBytesWithin(value, limit)
	}
	return types.ValueBytes(value) <= limit
}

// CheckStringLength checks if a string length exceeds the max_string_concat
// limit. Returns E_QUOTA if limit exceeded, E_NONE otherwise.
func (r *Session) CheckStringLength(length int) types.ErrorCode {
	limit := r.GetMaxStringConcat()
	if limit > 0 && length > limit {
		return types.E_QUOTA
	}
	return types.E_NONE
}

// CheckStringLimit checks if a string exceeds the max_string_concat limit.
// Returns E_QUOTA if limit exceeded, E_NONE otherwise.
func (r *Session) CheckStringLimit(s string) types.ErrorCode {
	return r.CheckStringLength(len(s))
}

// CheckStringLengthForTask is CheckStringLength against the limit the task
// running ctx sees: its own reloaded max_string_concat before commit, else
// the session-wide cache.
func (r *Session) CheckStringLengthForTask(ctx *task.Context, length int) types.ErrorCode {
	limit := r.maxStringConcatFor(ctx)
	if limit > 0 && length > limit {
		return types.E_QUOTA
	}
	return types.E_NONE
}

// CheckStringLimitForTask is CheckStringLimit against the task's own limit.
func (r *Session) CheckStringLimitForTask(ctx *task.Context, s string) types.ErrorCode {
	return r.CheckStringLengthForTask(ctx, len(s))
}

// checkOutputValueLimits applies the task's quotas to a produced value and
// its nested collection values.
func (ctx *Execution) checkOutputValueLimits(v types.Value) types.ErrorCode {
	switch v.Type() {
	case types.TYPE_STR:
		return ctx.Session.CheckStringLimitForTask(ctx.Context, v.Str())
	case types.TYPE_LIST:
		if err := ctx.Session.CheckListLimitForTask(ctx.Context, v); err != types.E_NONE {
			return err
		}
		for _, e := range v.Elements() {
			if err := ctx.checkOutputValueLimits(e); err != types.E_NONE {
				return err
			}
		}
	case types.TYPE_MAP:
		if err := ctx.Session.CheckMapLimitForTask(ctx.Context, v); err != types.E_NONE {
			return err
		}
		for _, pair := range v.Pairs() {
			if err := ctx.checkOutputValueLimits(pair[1]); err != types.E_NONE {
				return err
			}
		}
	}
	return types.E_NONE
}

func limitsDescriptors() []Descriptor {
	return []Descriptor{
		function("value_bytes", Pure, builtinValueBytes, 1, 1, -1).uncached(),
	}
}
