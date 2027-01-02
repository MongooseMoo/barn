package task

import (
	"context"
	"log/slog"

	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/coverage"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/internal/admission"
	"github.com/MongooseMoo/barn/internal/replay"
	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/types"
)

// Context holds the execution context for a MOO task
// This is passed through all evaluator methods to track:
// - Tick limits (infinite loop protection)
// - Current player/programmer (permissions)
// - Current object and verb (for 'this', 'caller', etc.)
type Context struct {
	ReplayTape        *replay.Tape
	CommandDiagnostic *metrics.Command // process-local, not part of MOO task-local state
	SliceContext      context.Context  // cancels waits in the current scheduled slice
	// Admission is borrowed only by synchronous nested VMs, never by forked work.
	Admission            *admission.Scope
	TicksRemaining       int64       // Infinite loop protection
	BuiltinTicksConsumed int64       // Non-opcode work to transfer into the VM tick counter
	Player               types.ObjID // Current player
	Programmer           types.ObjID // Effective permissions
	ThisObj              types.ObjID // Current 'this' (might be prototype for primitives)
	ThisValue            types.Value // Alternate value of 'this'; None uses the numbered ThisObj
	Verb                 string      // Current verb name

	// ServerOptions is the $server_options snapshot (limits and protected
	// builtins) this task loaded with load_server_options() while it still had
	// uncommitted writes; nil means the session-wide cache applies. Toast
	// applies the reload at once, but Barn publishes it session-wide only when
	// the task commits, so until then the loading task reads its own view
	// here. It is the same object the commit-time PendingEffect carries, and
	// it is cleared when the task's pending effects are flushed or discarded.
	ServerOptions *PendingServerOptions

	// IndexContext is the length of the collection currently being indexed
	// Used to resolve ^ and $ markers in sub-expressions like list[^..^+1]
	// -1 means no indexing context
	IndexContext int

	// MapFirstKey and MapLastKey hold the first/last keys when indexing a map
	// These are used so ^ and $ can resolve to actual keys instead of integers
	MapFirstKey types.Value
	MapLastKey  types.Value

	// TaskLocal stores task-local data (set via set_task_local, read via task_local)
	TaskLocal types.Value

	// TaskID is the unique identifier for this task
	TaskID int64

	// ThreadMode is the running activation's Toast-compatible background mode.
	// set_thread_mode() changes it for that activation only: every verb call,
	// pass(), eval(), and fork starts enabled, and the VM restores the caller's
	// mode from the frame when an activation returns or unwinds.
	ThreadMode bool

	// ServerInitiated indicates if this is a server-initiated call (do_login_command, etc.)
	// Server-initiated frames are excluded from callers() results
	ServerInitiated bool

	// Store is a reference to the object database (if available)
	// This allows builtins and limits to read server options from $server_options
	Store *dbstore.Store

	// StoreTxn is the stable read view for the current task slice.
	// Reads and writes use this view; the runtime publishes its writes on commit.
	StoreTxn *dbstore.StoreTxn

	// LiveStoreMutated is set after a task mutates Store directly outside
	// StoreTxn. Validation conflicts after this point must not retry the task
	// body, because the direct mutation cannot be rolled back.
	LiveStoreMutated bool

	// IrreversibleSideEffect is set after a task begins an immediate external
	// effect that cannot safely be replayed (logging, input injection, listeners,
	// outbound I/O, file/SQLite/process operations, and task control). Validation
	// conflicts after this point must not retry the whole task body.
	IrreversibleSideEffect bool

	// BeforeIrreversibleEffect, when the runtime arms it for a task attempt, runs
	// once, immediately before the attempt's first act that a whole-task re-run
	// could not undo: an irreversible external effect (IrreversibleSideEffect) or
	// a direct mutation of the live store (LiveStoreMutated). It returns true when
	// the attempt must stop right there and be re-run instead of acting (its
	// reads are already stale, so it could never commit); the builtin then
	// returns FlowAbortAttempt without acting. builtin names the builtin about
	// to act, for the runtime's commit gate accounting.
	BeforeIrreversibleEffect func(builtin string) bool

	// ConflictRetryRequested stops an unpublished attempt at a validation or
	// cancellation boundary. Every later irreversible act is refused, and the
	// VM unwinds at its next builtin boundary, including from a nested verb-call
	// VM. The runtime discards a cancelled attempt and retries a validation loss.
	ConflictRetryRequested bool

	// DeferredGC marks a recycle activation owned by the runtime's deferred
	// collector. Lifecycle requests from it must not wait on that same collector.
	DeferredGC bool

	// PendingEffects holds commit-deferred external effects in source call order.
	// Failed commits discard the log; successful commits replay it sequentially.
	PendingEffects []PendingEffect

	// Coverage is what this attempt records for the coverage_start() recording
	// the task belongs to, or nil when it belongs to none. It joins the
	// recording when the attempt commits, with PendingEffects.
	Coverage *coverage.Recording

	// MaxStringConcat is the maximum string length allowed by string-producing builtins
	// When a string operation would produce a result longer than this, E_QUOTA is returned
	// Default matches ToastStunt's DEFAULT_MAX_STRING_CONCAT
	MaxStringConcat int

	// RuntimeOptions holds server/runtime feature flags visible to builtins and VM execution.
	RuntimeOptions config.Options

	// Log optionally overrides Logger's default task-scoped logger.
	Log *slog.Logger
}

// Logger attaches task identity when requested, after the runtime and VM have
// bound the task ID and current activation. Contexts without a task ID log
// through the default logger.
func (ctx *Context) Logger() *slog.Logger {
	if ctx != nil && ctx.Log != nil {
		return ctx.Log
	}
	logger := slog.Default()
	if ctx == nil || ctx.TaskID == 0 {
		return logger
	}
	return logger.With(
		slog.Int64("task_id", ctx.TaskID),
		slog.Int64("player", int64(ctx.Player)),
		slog.String("verb", ctx.Verb),
	)
}

type PendingNotification struct {
	CommandDiagnostic *metrics.Command
	Player            types.ObjID
	Message           string
	NoFlush           bool
	NoNewline         bool
}

// ByteLength counts MOO output bytes, including the captured CRLF framing.
// Transport framing such as WebSocket frames and TLS records is excluded.
func (note PendingNotification) ByteLength() int {
	length := len(note.Message)
	if !note.NoNewline {
		length += 2
	}
	return length
}

type PendingConnectionSwitch struct {
	OldPlayer types.ObjID
	NewPlayer types.ObjID
	Silent    bool
}

type PendingEffectKind uint8

const (
	PendingEffectNotification PendingEffectKind = iota + 1
	PendingEffectConnectionSwitch
	PendingEffectBootPlayer
	PendingEffectServerOptions
	// PendingEffectAsyncStart launches an external operation (for example a
	// threaded SQLite statement) that completes by resuming the suspended task.
	// Deferring the launch to the commit keeps the operation from running for a
	// task attempt whose transaction is then discarded and re-executed.
	PendingEffectAsyncStart
	PendingEffectConnectionOption
	// PendingEffectCloseInvalidPlayer closes the connection of BootPlayer, whose
	// number is no longer valid, after every other effect of the slice.
	PendingEffectCloseInvalidPlayer
)

type PendingConnectionOption struct {
	ID    int64
	Name  string
	Value types.Value
}

// PendingInput describes the queue length change visible to the task
// before its deferred input operation is published.
type PendingInput struct {
	Player types.ObjID
	Bytes  int64
	Flush  bool
}

type PendingEffect struct {
	Kind             PendingEffectKind
	Notification     PendingNotification
	ConnectionSwitch PendingConnectionSwitch
	BootPlayer       types.ObjID
	ServerOptions    *PendingServerOptions // shared with Context.ServerOptions until flushed
	Start            func()                // PendingEffectAsyncStart: launches the operation
	Option           *PendingConnectionOption
	Input            *PendingInput
}

type PendingServerOptions struct {
	Loaded             int
	MaxStringConcat    int
	MaxListValueBytes  int
	MaxMapValueBytes   int
	MaxQueuedOutput    int64
	MaxStackDepth      int
	MaxCryptBcryptCost int
	MaxCryptSHARounds  int
	IncludeRTVars      bool
	MaxConcatCatchable bool
	ProtectedBuiltins  map[string]bool
}

// NewContext creates a new task context with default values.
// Store is intentionally left nil; callers with access to it must populate it
// before invoking store-backed builtins. Runtime services are supplied outside
// Context by the engine and VM.
func NewContext() *Context {
	return &Context{
		TicksRemaining:  300000, // Default tick limit (increased to handle long loops without suspend)
		Player:          types.ObjNothing,
		Programmer:      types.ObjNothing,
		ThisObj:         types.ObjNothing,
		ThisValue:       types.None,
		Verb:            "",
		IndexContext:    -1,      // -1 means not in an indexing context
		ThreadMode:      true,    // Toast default: background-capable mode enabled
		MaxStringConcat: 1000000, // Default 1MB string limit (matches test default)
		RuntimeOptions:  config.DefaultOptions(),
	}
}

// ConsumeTick decrements the tick count and returns true if ticks remain
func (ctx *Context) ConsumeTick() bool {
	ctx.TicksRemaining--
	return ctx.TicksRemaining > 0
}

// ChargeBuiltinTicks accounts for work performed within one builtin opcode.
func (ctx *Context) ChargeBuiltinTicks(ticks int64) bool {
	if ticks < 0 || ticks >= ctx.TicksRemaining {
		return false
	}
	ctx.TicksRemaining -= ticks
	ctx.BuiltinTicksConsumed += ticks
	return true
}

// CheckStringLimit returns E_QUOTA if the string length exceeds MaxStringConcat
// Returns E_NONE if the string is within limits
// Uses the global cached limit from load_server_options() if available
func (ctx *Context) CheckStringLimit(length int) types.ErrorCode {
	limit := ctx.MaxStringConcat

	// Try to read from global cache (set by load_server_options())
	// The cache is in builtins package, so we can't import it here
	// String builtins will need to check the cache themselves before calling this

	if limit > 0 && length > limit {
		return types.E_QUOTA
	}
	return types.E_NONE
}

// IsWizard reports whether the current programmer has the wizard flag in this
// task's view of the store. Toast's is_wizard(progr) reads the flag at every
// check (db_objects.cc is_wizard), so a programmer whose wizard flag is
// cleared, or who is recycled, loses wizard authority at once, even inside a
// verb that started as a wizard. The read goes through the task's transaction,
// so a concurrent change to the flag makes the task's commit stale.
func (c *Context) IsWizard() bool {
	if c == nil {
		return false
	}
	txn := c.StoreTxn
	if txn == nil {
		if c.Store == nil {
			return false
		}
		txn = c.Store.DirectTxn()
	}
	return txn.IsWizard(c.Programmer)
}
