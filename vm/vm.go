package vm

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/bytecode"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/trace"
	"github.com/MongooseMoo/barn/types"
)

// VM represents the bytecode virtual machine
type VM struct {
	// wideLocals is set while the instruction behind an OP_WIDE_LOCALS
	// prefix runs: its local operands are uint16 (fetchLocal).
	wideLocals    bool
	Stack         []types.Value     // Operand stack
	SP            int               // Stack pointer
	Frames        []*StackFrame     // Call stack
	FP            int               // Frame pointer
	Store         *dbstore.Store    // Object store
	Builtins      *builtins.Session // Builtin dispatch and mutable session
	Context       *task.Context     // Task context for builtins
	Task          *task.State       // Runtime task owning this execution
	TickLimit     int64             // Maximum ticks before E_MAXREC
	MaxStackDepth int               // Maximum VM call frames before E_MAXREC
	Ticks         int64             // Current tick count
	lookup        lookupReceiver    // see projectedLookup
	// Preempt is set only on a root VM whose owner may lend its admission
	// reservation mid-slice. Nested VMs started by builtins leave it nil: they
	// may run while their caller holds locks other invocations need. It
	// receives the VM so the owner can publish it while parked there.
	Preempt    func(*VM)
	ExternalIO interface {
		BeginExternalIO(string) bool
		EndExternalIO(*VM)
		CheckpointExternalIO(*VM)
	}
	checkpointIO bool
	// Resumable is set only on the root VM the runtime saves and resumes when
	// the task suspends. A nested VM started by a builtin drops a FlowSuspend,
	// so a builtin running there must not suspend.
	Resumable bool
	yielded   bool // VM has yielded control (suspend/fork)

	PendingWaifs []types.Value
	// PendingFinalizations retains direct finalizable identities as frames leave
	// scope. Ordinary GC still owns them during normal operation; shutdown uses
	// this lossless record after the final activation has already been popped.
	PendingFinalizations []types.Value
	pendingWaifIDs       map[types.WaifIdentity]pendingWaifQueues
	// Recently traversed immutable collections. Any queue drain invalidates
	// them because the next encounter may need to refill that queue.
	recentFinalizationCandidates [4]types.Value
	pendingFinalizationAnonIDs   map[types.ObjID]struct{}

	// builtinExec is the Execution handed to every builtin call from this VM,
	// created lazily with its service closures bound once and rebound to the
	// current Context/Task per call (see executeCallBuiltin).
	builtinExec                 *builtins.Execution
	builtinPendingFinalizations func() []types.Value

	frame *StackFrame // Cached top of Frames; kept in sync by pushFrame/popFrame
	// localStack is the contiguous backing store for verb-frame Locals: each
	// pushed frame takes the next NumLocals slots and popFrame releases them
	// LIFO, so a verb call no longer allocates its locals. framePool recycles
	// popped StackFrame structs (and their LoopStack/ExceptStack arrays).
	localStack      []types.Value
	framePool       []*StackFrame
	yieldResult     types.Result // Why we yielded
	resumeError     types.ErrorCode
	retryCheckpoint *RetryCheckpoint // frozen roots retained until the slice settles
	prof            profileState     // MOO profile sampling baseline (profile.go)

	// handlerTick is the outcome of the checked tick the last caught error's
	// named except variable charged (Toast's OP_PUT); the caller of
	// handleErrorWithReason aborts the task when it is not ticksOK.
	handlerTick tickOutcome

	// uncaughtError is the error to report if this run ends in an abort
	// (Toast's handler_verb_args); see holdUncaughtError.
	uncaughtError *types.Result

	listSliceMemo            types.ListSliceMemo
	lastWaifClassPropertyKey string
}

// pushFrame appends a call frame and updates the cached current-frame pointer.
func (vm *VM) pushFrame(f *StackFrame) {
	vm.Frames = append(vm.Frames, f)
	vm.frame = f
}

// popFrame removes the top call frame and updates the cached current-frame
// pointer to the new top (nil when the call stack is empty).
func (vm *VM) popFrame() {
	frame := vm.Frames[len(vm.Frames)-1]
	vm.collectPendingFinalizationsFromFrame(frame)
	stackEnd := min(vm.SP, len(vm.Stack))
	for i := max(0, frame.BasePointer); i < stackEnd; i++ {
		vm.collectPendingFinalizationsFromValue(vm.Stack[i])
	}
	vm.Frames = vm.Frames[:len(vm.Frames)-1]
	if n := len(vm.Frames); n > 0 {
		vm.frame = vm.Frames[n-1]
	} else {
		vm.frame = nil
	}
	vm.recycleFrame(frame)
}

// ReleaseFrames pops every frame a finished run left, recording what they held.
func (vm *VM) ReleaseFrames() {
	if len(vm.Frames) != 0 && vm.Task != nil {
		// The task's call stack still reads the frames' storage.
		vm.Task.DetachFrames()
	}
	for len(vm.Frames) > 0 {
		base := vm.CurrentFrame().BasePointer
		vm.popFrame()
		vm.SP = min(vm.SP, max(0, base))
	}
}

// ReleaseDeadTemporaries empties the compiler's temporaries that a suspended
// run will not read again, recording what they held. The construct that used
// one leaves its value there: a map literal keeps the map it built, a loop the
// list it went through. Toast keeps such values on the operand stack, which
// drops them.
func (vm *VM) ReleaseDeadTemporaries() {
	for _, frame := range vm.Frames {
		if frame.Program == nil {
			continue
		}
		for slot := len(frame.Program.VarNames); slot < len(frame.Locals); slot++ {
			value := frame.Locals[slot]
			if value.MayHoldFinalizable() && !frame.mayReadLocal(slot) {
				frame.Locals[slot] = types.Unbound
				vm.collectPendingFinalizationsFromValue(value)
			}
		}
	}
}

// mayReadLocal reports whether the frame can still read what a local holds:
// from where it goes on, from a handler it has installed or from the target of
// a jump that waits for a cleanup to finish.
func (frame *StackFrame) mayReadLocal(slot int) bool {
	ips := []int{frame.IP}
	for index := range frame.ExceptStack {
		handler := &frame.ExceptStack[index]
		if codes, ok := handler.CodesLocal(); ok && codes == slot {
			return true
		}
		ips = append(ips, handler.HandlerIP)
	}
	for _, pending := range frame.PendingReasons {
		if pending.Kind == task.PendingJump {
			ips = append(ips, pending.TargetIP)
		}
	}
	return frame.Program.ReadsLocalFrom(slot, ips...)
}

// maxFramePool bounds the recycled-frame list kept per VM.
const maxFramePool = 64

// allocLocals hands out n slots from the VM's contiguous locals stack, all
// Unbound. Frames pop LIFO, so recycleFrame releases exactly the top
// len(Locals) slots. Growth reallocates the backing array; outer frames keep
// their slices into the old array, which stays valid for them because every
// access goes through frame.Locals, never through vm.localStack by index.
//
// Every slot of vm.localStack past its length is Unbound, so the slots are
// handed out as they are: growth fills the new array's free tail, and
// recycleFrame and reset write Unbound back into the slots they release.
func (vm *VM) allocLocals(n int) []types.Value {
	base := len(vm.localStack)
	if cap(vm.localStack)-base < n {
		grown := make([]types.Value, base, max(2*cap(vm.localStack), base+n, initialStackCap))
		copy(grown, vm.localStack)
		fillUnbound(grown[base:cap(grown)])
		vm.localStack = grown
	}
	vm.localStack = vm.localStack[:base+n]
	return vm.localStack[base : base+n : base+n]
}

func fillUnbound(values []types.Value) {
	for i := range values {
		values[i] = types.Unbound
	}
}

// frameFrom returns a frame initialized to init, with the command variables
// at their defaults ("" for the strings, #-1 for dobj and iobj) and the type
// constants bound. It reuses a pooled StackFrame and its LoopStack/ExceptStack
// backing arrays when one is available. init's Locals must come from
// allocLocals with localsOnStack set, or be owned.
func (vm *VM) frameFrom(init StackFrame) *StackFrame {
	f := vm.frameWithoutCommandDefaults(init)
	if f.Program != nil {
		if !usesCommandSlots(f.Program) {
			f.commandSource = &f.CommandEnvironment
		}
		for index, slot := range commandSlots(f.Program) {
			value := types.NewStr("")
			if index >= 4 {
				value = types.NewObj(types.ObjNothing)
			}
			if slot != 0 {
				f.Locals[slot-1] = value
			} else {
				f.CommandEnvironment[index] = value
			}
		}
	}
	return f
}

// frameWithoutCommandDefaults is frameFrom for a caller that sets all six
// command variables itself (copyCommandLocals), so it leaves them unset.
func (vm *VM) frameWithoutCommandDefaults(init StackFrame) *StackFrame {
	f := vm.takeFrame()
	if init.LoopStack == nil {
		init.LoopStack = f.LoopStack
	}
	if init.ExceptStack == nil {
		init.ExceptStack = f.ExceptStack
	}
	*f = init
	bindTypeConstants(f)
	return f
}

// takeFrame returns a pooled StackFrame, or a new one. Every field is zero
// except LoopStack and ExceptStack, which are empty slices over the pooled
// frame's backing arrays (recycleFrame leaves it that way), so a caller that
// fills the frame in place sets only the fields it needs.
func (vm *VM) takeFrame() *StackFrame {
	if n := len(vm.framePool); n > 0 {
		f := vm.framePool[n-1]
		vm.framePool = vm.framePool[:n-1]
		return f
	}
	return new(StackFrame)
}

// bindTypeConstants binds the type constants (and true/false) the frame's
// program references, as every new frame must.
func bindTypeConstants(f *StackFrame) {
	if f.Program == nil {
		return
	}
	for _, constant := range f.Program.BuiltinSlots.TypeConstants {
		f.Locals[constant.Slot-1] = constant.Value
	}
}

// recycleFrame returns a popped frame's resources to the VM: its locals slots
// (the top of localStack) and the struct itself. Nothing may read a frame
// after popFrame — Return and HandleError copy what they need first.
func (vm *VM) recycleFrame(f *StackFrame) {
	if f.localsOnStack {
		vm.releaseSlots(f.Locals)
		if f.argsOnStack {
			vm.releaseSlots(f.Args)
		}
	}
	loops, handlers := f.LoopStack[:0], f.ExceptStack[:0]
	// A popped loop entry stays in the backing array past len, and its
	// Iterator/End can hold MOO values, so the whole array is cleared.
	clear(f.LoopStack[:cap(f.LoopStack)])
	// A handler holds no MOO value, only its error-code slice, and every push
	// overwrites an entry whole, so only the handlers still live are cleared.
	clear(f.ExceptStack)
	// Cleared in place: a composite literal builds the whole frame first and
	// then copies it over.
	*f = StackFrame{}
	f.LoopStack, f.ExceptStack = loops, handlers
	if len(vm.framePool) < maxFramePool {
		vm.framePool = append(vm.framePool, f)
	}
}

// The stack may have grown since the frame took these slots. Release the
// original slice too in that case, so an outer frame cannot pin its values.
func (vm *VM) releaseSlots(slots []types.Value) {
	n := len(vm.localStack) - len(slots)
	if n < 0 {
		clear(slots)
		return
	}
	released := vm.localStack[n:]
	if len(slots) > 0 && &slots[0] != &released[0] {
		clear(slots)
	}
	fillUnbound(released)
	vm.localStack = vm.localStack[:n]
}

// StackFrame represents a call frame
type StackFrame struct {
	Program            *bytecode.Program // Bytecode program
	IP                 int               // Instruction pointer
	BasePointer        int               // Stack base for this frame
	Locals             []types.Value     // Local variables
	CommandEnvironment [6]types.Value    // Inherited values absent from source locals
	// commandSource borrows all six scalar command values from a stopped
	// caller (or points at our own defaults). Nil for mixed or rooted values.
	commandSource     *[6]types.Value
	activation        task.ActivationLink
	initialProgrammer types.ObjID
	argsOnStack       bool                 // argument segment immediately below locals
	This              types.ObjID          // Current object
	ThisValue         types.Value          // Actual non-object receiver for anonymous/waif/primitive calls; None for objects
	Player            types.ObjID          // Player context
	Verb              string               // Verb name as invoked (the `verb` variable; used by callers()/task_stack())
	StoredVerb        string               // Verb's stored name spec incl. wildcards (e.g. "eval*-d"); used by printed tracebacks
	StoredVerbNames   []string             // Lazy live-frame form; verb name slices are immutable under copy-on-write storage
	Caller            types.ObjID          // Calling object
	CallerValue       *types.Value         // The caller when it is not an object number (a waif, anonymous object or primitive), for a frame no frame below it called: a fork child or a restored root; nil otherwise
	PlayerVariable    *types.ObjID         // The player variable a fork body inherited when it differs from Player and the program has no player slot (a restored fork of a wizard verb that set player); nil otherwise
	VerbLoc           types.ObjID          // Object where the current verb is defined (for pass())
	Args              []types.Value        // Original args passed to this verb
	LoopStack         []bytecode.LoopState // Nested loop state
	ExceptStack       []bytecode.Handler   // Exception handlers
	PendingReasons    []pendingReason      // Owner-scoped unwind reasons, outermost first
	VerbDebug         bool                 // Verb's 'd' flag: when false, runtime errors are pushed as values instead of raising exceptions
	DiscardReturn     bool                 // Caller consumes this verb only for side effects
	ReturnLocal       int                  // One-based caller local receiving a WAIF setter result
	BuiltinCaller     string
	BuiltinPC         int

	// An installed program's builtin layout and a session's registry are
	// immutable. Keep the identities so replacing either input invalidates
	// the cached answer, including after restoring or reusing a frame.
	builtinLayoutProgram  *bytecode.Program
	builtinLayoutSession  *builtins.Session
	builtinLayoutAccepted bool

	CodeInstall   *types.CodeInstall // The code write this frame's verb code came from, for line coverage; nil when restored from source
	CoverageNames []string           // The verb's names for line coverage where StoredVerbNames is not kept (fork bodies, server hooks)
	// coverageContinueTarget is one more than the ContinueTargets instruction
	// a `continue` just jumped to, so line coverage skips that landing; 0 when
	// none. Set only while a coverage recording is active.
	coverageContinueTarget int

	// Saved context fields — restored when this frame is popped (Return / HandleError).
	// Only set for verb-call frames (not the initial frame).
	IsVerbCall          bool                           // True if this frame was pushed by executeCallVerb
	IsEvalFrame         bool                           // True if this frame was pushed by eval() builtin
	SavedThisObj        types.ObjID                    // ctx.ThisObj before verb call
	SavedThisValue      types.Value                    // ctx.ThisValue before verb call
	SavedVerb           string                         // ctx.Verb before verb call
	SavedProgrammer     types.ObjID                    // ctx.Programmer before verb call
	SavedThreadMode     bool                           // ctx.ThreadMode (the caller activation's mode) before verb call
	MoveContinuation    *task.MoveContinuationSnapshot // move() lifecycle state owned by this verb frame
	RecycleContinuation *recycleContinuation           // recycle() state owned by this verb frame

	// localsOnStack is true when Locals is a segment of vm.localStack (set by
	// allocLocals) and must be released on pop; frames restored from a
	// snapshot own their Locals slice.
	localsOnStack bool
	// Privately initialized nested verb frames track which locals may need a
	// finalization scan. Externally initialized and wide frames scan all locals.
	tracksFinalizationLocals bool
	// Sticky until pop. Scalar overwrites can bypass bookkeeping because the
	// visitor checks each marked slot's current value before collecting it.
	localFinalizationCandidates uint64
	// Covers original arguments, both receivers and the inherited command
	// environment. Pending reasons, loops and continuations are separate.
	noNonLocalFinalizationRoots bool

	// Scratch for sequential map reads. The authoritative map and cursor
	// live in Locals, including when a nested loop reuses this iterator.
	mapIterator types.MapIterator
}

func (frame *StackFrame) noteFinalizationRoot(value types.Value) {
	if value.CouldHoldFinalizable() {
		frame.noNonLocalFinalizationRoots = false
	}
}

func (frame *StackFrame) setLocal(index int, value types.Value) {
	frame.Locals[index] = value
	frame.noteFinalizationLocal(index, value)
}

func (frame *StackFrame) noteFinalizationLocal(index int, value types.Value) {
	if value.CouldHoldFinalizable() {
		frame.localFinalizationCandidates |= uint64(1) << uint(index)
	}
}

// NewVM creates a new virtual machine
func NewVM(store *dbstore.Store, session *builtins.Session) *VM {
	return &VM{
		Stack:         make([]types.Value, 0, initialStackCap),
		SP:            0,
		Frames:        make([]*StackFrame, 0, initialFramesCap),
		FP:            0,
		Store:         store,
		Builtins:      session,
		TickLimit:     defaultTickLimit,
		MaxStackDepth: defaultMaxStackDepth,
		Ticks:         0,
	}
}

func (vm *VM) checkFrameLimit() error {
	if vm.MaxStackDepth > 0 && len(vm.Frames) >= vm.MaxStackDepth {
		return MooError{Code: types.E_MAXREC, Reason: types.ExceptionReasonFrameDepth}
	}
	return nil
}

// Run executes a program and returns the result.
// The returned Result encodes the flow control: FlowReturn for normal completion,
// FlowException for uncaught errors, FlowSuspend when a suspend() yields control,
// and FlowFork when a fork statement yields control.
func (vm *VM) Run(prog *bytecode.Program) types.Result {
	vm.beginProgram(prog)
	vm.profileEnter()
	result := vm.executeLoop()
	vm.profileExit()
	return vm.settleUncaughtError(result)
}

// beginProgram pushes the initial (non-verb) frame for prog and primes the
// tick balance, leaving the VM ready for executeLoop or Step-driven execution.
func (vm *VM) beginProgram(prog *bytecode.Program) {
	vm.ensureContextDependencies()

	// Create initial frame
	frame := vm.frameFrom(StackFrame{
		Program:       prog,
		IP:            0,
		BasePointer:   vm.SP,
		Locals:        vm.allocLocals(prog.NumLocals),
		localsOnStack: true,
		This:          types.ObjNothing,
		ThisValue:     types.None,
		Player:        vm.Context.Player,
		Verb:          "",
		Caller:        types.ObjNothing,
		VerbDebug:     true, // Default: errors propagate as exceptions
	})

	vm.pushFrame(frame)
	vm.FP = 0
	vm.syncContextTicks()
}

// RunWithVerbContext executes a program with verb context variables pre-populated
// in the initial frame. This is used by the engine for top-level verb execution
// (command verbs and server hooks like do_login_command).
func (vm *VM) RunWithVerbContext(prog *bytecode.Program, thisObj types.ObjID, player types.ObjID, caller types.ObjID, verbName string, verbLoc types.ObjID, args []types.Value) types.Result {
	vm.ensureContextDependencies()

	frame := vm.PrepareVerbFrame(prog, thisObj, player, caller, verbName, verbLoc, args)

	// Pre-populate verb context variables
	SetLocalBySlot(frame, prog.BuiltinSlots.This, types.NewObj(thisObj))
	SetLocalBySlot(frame, prog.BuiltinSlots.Player, types.NewObj(player))
	SetLocalBySlot(frame, prog.BuiltinSlots.Caller, types.NewObj(caller))
	SetLocalBySlot(frame, prog.BuiltinSlots.Verb, types.NewStr(verbName))
	SetLocalBySlot(frame, prog.BuiltinSlots.Args, types.NewList(args))
	vm.syncContextTicks()

	vm.profileEnter()
	result := vm.executeLoop()
	vm.profileExit()
	return vm.settleUncaughtError(result)
}

func (vm *VM) syncContextTicks() {
	if vm.Context == nil {
		return
	}
	left := vm.TickLimit - vm.Ticks
	if left < 0 {
		left = 0
	}
	vm.Context.TicksRemaining = left
}

// Fast-path dispatch kinds. Opcode values are sparse, so switching on them
// directly compiles to a binary search whose depth grows with every case
// added; mapping through fastKinds first gives a dense key that Go compiles
// to a jump table, so extra fast-path cases do not tax the existing ones.
const (
	fkNone uint8 = iota
	fkImm
	fkGetVar
	fkPush
	fkSetVar
	fkAdd
	fkPop
	fkJump
	fkJumpIfFalse
	fkForRangeCheck
	fkForRangeNext
	fkLoop
	fkSub
	fkMul
	fkMod
	fkBitAnd
	fkBitOr
	fkBitXor
	fkShl
	fkShr
	fkPow
	fkBitNot
	fkLt
	fkGt
	fkEq
	fkNe
	fkLe
	fkGe
	fkNot
	fkNeg
	fkDup
	fkCallBuiltin
	fkIndex
	fkForListLoad
	fkSetLocal
	fkPushInt
	fkForListCheck
	fkForListLoadValue
	fkCheckArgs
	fkMakeList
	fkCallVerb
	fkReturn
	fkGetProp
	fkGetDynamic
	fkIndexKeyed
	fkKeyedConstant
	fkDiv
	fkLogical
	fkForListColumns
	fkTryFinally
	fkEndFinally
	fkSplice
	fkTryExcept
	fkEndExcept
	fkIterPrep
	fkIn
)

var fastKinds = func() (t [256]uint8) {
	for op := 0; op < 256; op++ {
		if bytecode.IsImmediateInt(bytecode.OpCode(op)) {
			t[op] = fkImm
		}
	}
	t[bytecode.OP_GET_VAR] = fkGetVar
	t[bytecode.OP_PUSH] = fkPush
	t[bytecode.OP_SET_VAR] = fkSetVar
	t[bytecode.OP_ADD] = fkAdd
	t[bytecode.OP_STRING_APPEND] = fkAdd
	t[bytecode.OP_POP] = fkPop
	t[bytecode.OP_JUMP_WIDE] = fkJump
	t[bytecode.OP_JUMP_IF_FALSE_WIDE] = fkJumpIfFalse
	t[bytecode.OP_FOR_RANGE_CHECK_WIDE] = fkForRangeCheck
	t[bytecode.OP_FOR_RANGE_NEXT_WIDE] = fkForRangeNext
	t[bytecode.OP_LOOP_WIDE] = fkLoop
	t[bytecode.OP_SUB] = fkSub
	t[bytecode.OP_MUL] = fkMul
	t[bytecode.OP_MOD] = fkMod
	t[bytecode.OP_BITAND] = fkBitAnd
	t[bytecode.OP_BITOR] = fkBitOr
	t[bytecode.OP_BITXOR] = fkBitXor
	t[bytecode.OP_SHL] = fkShl
	t[bytecode.OP_SHR] = fkShr
	t[bytecode.OP_POW] = fkPow
	t[bytecode.OP_BITNOT] = fkBitNot
	t[bytecode.OP_LT] = fkLt
	t[bytecode.OP_GT] = fkGt
	t[bytecode.OP_EQ] = fkEq
	t[bytecode.OP_NE] = fkNe
	t[bytecode.OP_LE] = fkLe
	t[bytecode.OP_GE] = fkGe
	t[bytecode.OP_NOT] = fkNot
	t[bytecode.OP_NEG] = fkNeg
	t[bytecode.OP_DUP] = fkDup
	t[bytecode.OP_CALL_BUILTIN] = fkCallBuiltin
	t[bytecode.OP_INDEX] = fkIndex
	t[bytecode.OP_FOR_LIST_LOAD] = fkForListLoad
	t[bytecode.OP_SET_LOCAL] = fkSetLocal
	t[bytecode.OP_PUSH_INT] = fkPushInt
	t[bytecode.OP_FOR_LIST_CHECK_WIDE] = fkForListCheck
	t[bytecode.OP_FOR_LIST_LOAD_VALUE] = fkForListLoadValue
	t[bytecode.OP_CHECK_ARGS] = fkCheckArgs
	t[bytecode.OP_MAKE_LIST] = fkMakeList
	t[bytecode.OP_CALL_VERB] = fkCallVerb
	t[bytecode.OP_CALL_VERB_WIDE] = fkCallVerb
	t[bytecode.OP_CALL_VERB_DYNAMIC] = fkCallVerb
	t[bytecode.OP_RETURN], t[bytecode.OP_RETURN_NONE] = fkReturn, fkReturn
	t[bytecode.OP_GET_PROP] = fkGetProp
	t[bytecode.OP_GET_PROP_WIDE] = fkGetProp
	t[bytecode.OP_GET_PROP_DYNAMIC] = fkGetDynamic
	t[bytecode.OP_INDEX_KEYED] = fkIndexKeyed
	t[bytecode.OP_GET_PROP_KEYED] = fkKeyedConstant
	t[bytecode.OP_DIV] = fkDiv
	t[bytecode.OP_AND_WIDE] = fkLogical
	t[bytecode.OP_OR_WIDE] = fkLogical
	t[bytecode.OP_FOR_LIST_LOAD_COLUMNS] = fkForListColumns
	t[bytecode.OP_TRY_FINALLY_WIDE] = fkTryFinally
	t[bytecode.OP_END_FINALLY_WIDE] = fkEndFinally
	t[bytecode.OP_SPLICE] = fkSplice
	t[bytecode.OP_TRY_EXCEPT_LOCAL_WIDE] = fkTryExcept
	t[bytecode.OP_END_EXCEPT] = fkEndExcept
	t[bytecode.OP_ITER_PREP] = fkIterPrep
	t[bytecode.OP_IN] = fkIn
	return t
}()

// Tick accounting mirrors ToastStunt's run loop (execute.cc): a ticking
// opcode, ordinary or (since 2.8, fdfa9ae) extended at or above EOP_CATCH,
// decrements the budget and aborts the task, without running, when the budget
// reaches zero. bytecode.InstructionTicks says what each instruction charges.
// The task context's TicksRemaining mirror is refreshed before every
// generic-path instruction (builtins read it) and on exit, not per tick.

type tickOutcome uint8

const (
	ticksOK tickOutcome = iota
	ticksExhausted
	secondsExhausted
)

// chargeTicks charges an instruction's ticks before it runs. The limit test
// precedes the seconds test, as in Toast. Clock reads are amortized: the
// seconds budget is consulted whenever the count crosses a multiple of 1024,
// which also bounds a non-yielding loop on either dispatch path.
func (vm *VM) chargeTicks(ticks int64) tickOutcome {
	before := vm.Ticks
	vm.Ticks += ticks
	if vm.Ticks >= vm.TickLimit {
		return ticksExhausted
	}
	if vm.Ticks>>10 != before>>10 && vm.tickCheckpoint() {
		return secondsExhausted
	}
	return ticksOK
}

// fastTick charges the single checked tick of a fast-path instruction. It
// declines, charging nothing, when that tick would exhaust the budget or reach
// a seconds checkpoint; the instruction then takes the generic path, which
// performs both tests. Small enough to inline.
func (vm *VM) fastTick() bool {
	t := vm.Ticks + 1
	if t >= vm.TickLimit || t&1023 == 0 {
		return false
	}
	vm.Ticks = t
	return true
}

// tickCheckpoint is the amortized boundary where a MOO profile sample is
// taken (when a session is active) and a root VM may lend its admission
// reservation before the seconds budget is checked.
func (vm *VM) tickCheckpoint() bool {
	profiling := vm.profileCheckpoint()
	if vm.Preempt != nil {
		for _, f := range vm.Frames {
			f.publishArgs()
		}
		vm.Preempt(vm)
		if profiling {
			// Time spent waiting to be readmitted is not billed.
			vm.prof.time = time.Now()
		}
	}
	return vm.Task != nil && vm.Task.SecondsExhausted()
}

// topInts returns the two operands on top of the stack when both are ints.
// Small enough to inline; used by the fast-path binary operators.
func (vm *VM) topInts() (a, b int64, ok bool) {
	if vm.SP < 2 {
		return 0, 0, false
	}
	x, y := vm.Stack[vm.SP-2], vm.Stack[vm.SP-1]
	if x.Type() != types.TYPE_INT || y.Type() != types.TYPE_INT {
		return 0, 0, false
	}
	return x.Int(), y.Int(), true
}

// replaceTop2 pops two operands and pushes v in their place.
func (vm *VM) replaceTop2(v types.Value) {
	vm.Stack[vm.SP-2] = v
	vm.SP--
}

// fastIntBinary applies an int/int operation to the top two
// operands and reports whether it did. Any other operand pairing (floats,
// promotion, bools, strings, errors) returns false so the generic operator --
// the single source of truth for those rules -- handles it. Deliberately not
// inlined: see the call site in executeLoop.
//
//go:noinline
func (vm *VM) fastIntBinary(kind uint8) bool {
	a, b, ok := vm.topInts()
	if !ok {
		return false
	}
	r, ok := intBinary(kind, a, b)
	if ok {
		vm.replaceTop2(types.NewInt(r))
	}
	return ok
}

func intBinary(kind uint8, a, b int64) (int64, bool) {
	var r int64
	switch kind {
	case fkAdd:
		r = a + b
	case fkDiv:
		if b == 0 {
			return 0, false
		}
		r = a / b
	case fkSub:
		r = a - b
	case fkMul:
		r = a * b
	case fkBitAnd:
		r = a & b
	case fkBitOr:
		r = a | b
	case fkBitXor:
		r = a ^ b
	case fkShl, fkShr:
		if uint64(b) > 64 {
			return 0, false
		}
		if kind == fkShl {
			r = a << uint(b)
		} else {
			r = int64(uint64(a) >> uint(b))
		}
	case fkPow:
		if b < 0 {
			return 0, false
		}
		r = intPowNonnegative(a, b)
	case fkLt:
		r = boolInt(a < b)
	case fkGt:
		r = boolInt(a > b)
	case fkNe:
		r = boolInt(a != b)
	case fkLe:
		r = boolInt(a <= b)
	case fkGe:
		r = boolInt(a >= b)
	case fkMod:
		// Floored modulo, as executeMod: sign follows the divisor. Zero
		// divisor falls through so the generic path raises E_DIV.
		if b == 0 {
			return 0, false
		}
		r = a % b
		if r != 0 && (r < 0) != (b < 0) {
			r += b
		}
	case fkCallBuiltin: // a register loop's call, not arithmetic
		return 0, false
	default: // fkEq
		r = boolInt(a == b)
	}
	return r, true
}

func (vm *VM) fastFloatBinary(kind uint8) bool {
	if vm.SP < 2 {
		return false
	}
	x, y := vm.Stack[vm.SP-2], vm.Stack[vm.SP-1]
	if x.Type() != types.TYPE_FLOAT || y.Type() != types.TYPE_FLOAT {
		return false
	}
	a, b := x.Float(), y.Float()
	var r float64
	switch kind {
	case fkSub:
		r = a - b
	case fkMul:
		r = a * b
	case fkDiv:
		if b == 0 {
			return false
		}
		r = a / b
	default:
		return false
	}
	if math.IsNaN(r) || math.IsInf(r, 0) {
		return false
	}
	vm.replaceTop2(types.NewFloat(r))
	return true
}

// fastListIndex handles INDEX for a list and an in-range int subscript; any
// other shape (strings, maps, out-of-range, wrong types) returns false and
// the generic executeIndex applies its rules. Out of line like fastIntBinary.
//
//go:noinline
func (vm *VM) fastListIndex() bool {
	if vm.SP < 2 {
		return false
	}
	coll, idx := vm.Stack[vm.SP-2], vm.Stack[vm.SP-1]
	if coll.Type() != types.TYPE_LIST || idx.Type() != types.TYPE_INT {
		return false
	}
	i := idx.Int()
	if i < 1 || i > int64(coll.Len()) {
		return false
	}
	vm.replaceTop2(coll.Get(int(i)))
	return true
}

// fastEqual replaces the top two operands with the result of == (or != when
// equal is false). Equality never raises, so no operand pair is left to the
// generic operators. Out of line like fastIntBinary.
//
//go:noinline
func (vm *VM) fastEqual(equal bool) {
	a, b, ints := vm.topInts()
	same := a == b
	if !ints {
		same = vm.valuesEqual(vm.Stack[vm.SP-2], vm.Stack[vm.SP-1])
	}
	vm.replaceTop2(types.NewInt(boolInt(same == equal)))
}

// fastListMembership handles IN for a list, which cannot raise. Out of line
// like fastIntBinary.
//
//go:noinline
func (vm *VM) fastListMembership() bool {
	if vm.SP < 2 || vm.Stack[vm.SP-1].Type() != types.TYPE_LIST {
		return false
	}
	vm.replaceTop2(types.NewInt(int64(vm.listIndex(vm.Stack[vm.SP-2], vm.Stack[vm.SP-1]))))
	return true
}

// fastForListLoad handles the non-pairs FOR_LIST_LOAD (operands: list slot,
// index slot, value slot, is-pairs slot). The pairs form and non-list
// iterators return false for the generic case. Mirrors Execute exactly,
// including release bookkeeping for the overwritten loop variable. Out of line.
//
//go:noinline
func (vm *VM) fastForListLoad(cur *StackFrame, code []byte, ip int) bool {
	list := cur.Locals[code[ip+1]]
	if list.Type() != types.TYPE_LIST || cur.Locals[code[ip+4]].Truthy() {
		return false
	}
	valueIdx := code[ip+3]
	vm.releaseLocal(cur.Locals[valueIdx])
	cur.setLocal(int(valueIdx), list.Get(int(cur.Locals[code[ip+2]].Int())))
	return true
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// releaseLocal records the finalization/GC bookkeeping owed when a local
// variable's previous value goes out of scope on assignment. Shared by the
// SET_VAR fast path and Execute's SET_VAR case.
func (vm *VM) releaseLocal(previous types.Value) {
	if previous.CouldHoldFinalizable() {
		vm.collectPendingFinalizationsFromValue(previous)
	}
}

func (vm *VM) ensureContextDependencies() {
	if vm.Context == nil {
		vm.Context = task.NewContext()
	}
	vm.Context.Store = vm.Store
	if vm.Context.StoreTxn == nil && vm.Store != nil {
		vm.Context.StoreTxn = vm.Store.DirectTxn()
	}
}

// PrepareVerbFrame creates and pushes an initial frame for a verb without starting
// execution. Returns the frame so the caller can set additional local variables
// (e.g. argstr, dobjstr, etc.) before calling ExecuteLoop().
func (vm *VM) PrepareVerbFrame(prog *bytecode.Program, thisObj types.ObjID, player types.ObjID, caller types.ObjID, verbName string, verbLoc types.ObjID, args []types.Value) *StackFrame {
	frame := vm.frameFrom(StackFrame{
		Program:       prog,
		IP:            0,
		BasePointer:   vm.SP,
		Locals:        vm.allocLocals(prog.NumLocals),
		localsOnStack: true,
		This:          thisObj,
		ThisValue:     types.None,
		Player:        player,
		Verb:          verbName,
		Caller:        caller,
		VerbLoc:       verbLoc,
		Args:          args,
		VerbDebug:     true, // Default: errors propagate as exceptions
	})

	vm.pushFrame(frame)
	vm.FP = 0
	return frame
}

// ExecuteLoop starts the VM's execution loop. Use this after PrepareVerbFrame
// to begin execution after setting up initial variables.
func (vm *VM) ExecuteLoop() types.Result {
	vm.ensureContextDependencies()
	vm.profileEnter()
	result := vm.executeLoop()
	vm.profileExit()
	return vm.settleUncaughtError(result)
}

// IsYielded returns whether the VM has yielded (suspended or forked) and needs Resume().
func (vm *VM) IsYielded() bool {
	return vm.yielded
}

// Resume continues execution after a yield (suspend or fork).
// The VM's PC and stack are still intact from the yield point.
func (vm *VM) Resume() types.Result {
	vm.ensureContextDependencies()
	if vm.Task != nil && vm.Task.BeginCPUExecution() {
		defer vm.Task.EndCPUExecution()
	}
	if vm.yieldResult.Flow == types.FlowSuspend {
		// The consumer of an operand records nothing. The suspend settled what
		// was recorded before it, so record what the stack still holds, the
		// value suspend() returns included.
		for _, value := range vm.Stack[:vm.SP] {
			vm.collectPendingFinalizationsFromValue(value)
		}
	}
	vm.profileEnter()
	result := vm.resume()
	vm.profileExit()
	return vm.settleUncaughtError(result)
}

func (vm *VM) resume() types.Result {
	vm.yielded = false
	vm.yieldResult = types.Result{}
	if vm.resumeError != types.E_NONE {
		errCode := vm.resumeError
		vm.resumeError = types.E_NONE
		frame := vm.CurrentFrame()
		if frame != nil && !frame.VerbDebug {
			if vm.SP > 0 {
				vm.Stack[vm.SP-1] = types.NewErr(errCode)
			}
			return vm.executeLoop()
		}
		resumeErr := VMException{
			Code:  errCode,
			Value: types.None,
		}
		stackSnapshot := vm.uncaughtStackSnapshot(resumeErr)
		handled, exceptionValue, reason := vm.handleErrorWithReason(resumeErr)
		if !handled {
			return types.Result{
				Flow:      types.FlowException,
				Error:     errCode,
				Reason:    outwardExceptionReason(errCode, reason),
				Val:       exceptionValue,
				CallStack: stackSnapshot,
			}
		}
		if stackSnapshot != nil && vm.uncaughtError != nil {
			vm.uncaughtError.CallStack = stackSnapshot
		}
		switch vm.handlerTick {
		case ticksExhausted:
			return vm.tickLimitResult()
		case secondsExhausted:
			return vm.secondsLimitResult()
		}
		if vm.yielded {
			return vm.yieldResult
		}
	}
	return vm.executeLoop()
}

// uncaughtStackSnapshot captures the activation stack for err before
// handleErrorWithReason unwinds it, or returns nil when a handler will catch
// err. An uncaught error's Result carries it as CallStack, which becomes the
// traceback, #0:handle_uncaught_error's stack argument and the log record; the
// error keeps it while finally bodies run (uncaughtError).
// Call it while the raising frame is still current.
func (vm *VM) uncaughtStackSnapshot(err error) []types.ActivationFrame {
	if !vm.uncaught(raisedCodeOf(err)) {
		return nil
	}
	var pending VMException
	var vmStack []types.ActivationFrame
	if errors.As(err, &pending) {
		vmStack = activationFramesForException(pending)
	}
	if len(vmStack) == 0 {
		vmStack = vm.snapshotActivationFrames(vm.CurrentLine())
	}
	if len(vmStack) > 0 {
		return vmStack
	}
	if vm.Task != nil {
		return vm.Task.GetCallStack()
	}
	return nil
}

// SetResumeValue replaces the top-of-stack value that was pushed when a
// builtin returned FlowSuspend. By default the VM pushes 0 (correct for
// suspend()), but read() needs to deliver the input line string. Call this
// before Resume(). Error values normally resume as exceptions; extension
// builtins such as read_stdin can instead return them as literal values.
func (vm *VM) SetResumeValue(val types.Value, errorAsValue bool) {
	if val.Type() == types.TYPE_ERR && !errorAsValue {
		vm.resumeError = val.ErrCode()
		return
	}
	vm.resumeError = types.E_NONE
	if vm.SP > 0 {
		vm.Stack[vm.SP-1] = val
	}
}

// SetForkResult sets the fork variable in the current frame to the child task ID.
// This should be called after the engine creates the child task, before Resume().
func (vm *VM) SetForkResult(childTaskID int64) {
	if vm.yieldResult.Flow == types.FlowFork && vm.yieldResult.ForkInfo != nil {
		varName := vm.yieldResult.ForkInfo.VarName
		if varName != "" {
			frame := vm.CurrentFrame()
			if frame != nil {
				SetLocalByName(frame, frame.Program, varName, types.NewInt(childTaskID))
			}
		}
	}
}

// RejectFork resumes a refused fork as a statement error, with no local assignment.
func (vm *VM) RejectFork(code types.ErrorCode) {
	if vm.yieldResult.Flow == types.FlowFork && vm.CurrentFrame().VerbDebug {
		vm.resumeError = code
	}
}

// executeLoop is the core execution loop shared by Run() and Resume().
func (vm *VM) executeLoop() types.Result {
	if vm.Task != nil && vm.Task.BeginCPUExecution() {
		defer vm.Task.EndCPUExecution()
	}
	// The fast path does not mirror ticks into the task context; publish the
	// final balance however the loop exits.
	defer vm.syncContextTicks()
	// Hot path. Two invariants let this loop skip per-opcode bookkeeping that
	// earlier revisions paid for on every single instruction:
	//
	//  1. vm.frame is nil exactly when vm.Frames is empty (maintained by
	//     pushFrame/popFrame), so the loop condition is the cheap pointer test
	//     `vm.frame != nil` instead of reloading len(vm.Frames) each iteration.
	//
	//  2. TERMINATOR INVARIANT: every compiled program ends in a frame-popping
	//     terminal opcode (OP_RETURN or OP_RETURN_NONE). The compiler emits one
	//     at the end of every program / verb / eval body (see
	//     bytecode/compiler.go Compile + CompileStatements) and
	//     Program.ExtractForkBody appends OP_RETURN_NONE to fork sub-programs.
	//     Execution therefore can never "fall off the end" of Code: it always
	//     reaches the terminator, which pops the frame and (for OP_RETURN_NONE)
	//     yields the MOO default of 0. This lets the loop fetch Code[IP]
	//     directly and drop the per-opcode `IP >= len(Code)` bounds check that
	//     used to be the single hottest line in the interpreter (~13% of CPU).
	//     Guarded by TestFallOffEndReturnsZero, TestEmptyProgramReturnsZero, and
	//     TestEveryCompiledProgramEndsWithTerminator.
	var properties [7]propertyReadSite
	var assignments [4]propertyAssignment
	var propertyMask uint8
	var loop registerLoop
	var tag opTagger
	if opTagging {
		tag.begin()
		defer tag.end()
	}
dispatch:
	for vm.frame != nil {
		if vm.checkpointIO {
			// The result or the caught error is now on the stack. A suspend
			// instead uses the ordinary saved continuation on resume.
			vm.checkpointIO = false
			vm.ExternalIO.CheckpointExternalIO(vm)
		}
		// Frame-changing instructions restart here after committing their IP.
		cur := vm.frame
		code := cur.Program.Code
		locals := cur.Locals
		ip := cur.IP
		var op bytecode.OpCode
		var err error
		var ticks int64
		var zeroTickPrefix bool

		// LINE COVERAGE. While the task belongs to a coverage_start()
		// recording, every instruction is noted before it runs and takes the
		// generic path, which charges the same ticks as the fast path, so
		// recording changes no tick count (Mongoose fork execute.cc records in
		// its one dispatch loop). With no recording this is one test per
		// generic instruction and nothing on the fast path.
		if vm.Context != nil && vm.Context.Coverage != nil {
			vm.recordCoverage(cur, ip)
			op = bytecode.OpCode(code[ip])
			goto generic
		}

		// DISPATCH FAST PATH. The opcodes below make up essentially every hot
		// loop the compiler emits (see the bench corpus in perf_bench_test.go).
		// Handling them here, with code/ip held in locals, avoids the call into
		// Execute -- whose single giant switch costs a ~240-byte frame plus
		// operand re-derivation through vm.frame on every instruction.
		//
		// Contract: a case only PEEKS operands until it is certain it handles
		// the instruction completely; then it commits (ip, stack, locals) and
		// continues the inner loop. On any guard failure it falls through
		// untouched to the generic path, so every error, promotion, and edge
		// case is still served by the one implementation in Execute. Shared
		// bookkeeping (releaseLocal, fastTick, wideOperand) is factored so the
		// two paths cannot drift.
		//
		// IP WRITE-BACK: the fast path advances only the local ip; cur.IP is
		// stale while it runs. Calls and returns store it before changing
		// frames. The generic path stores it before reaching any other
		// observer (Execute, tick and seconds limits, errors, yields). Helpers
		// take ip as an argument. Guarded by the tests in
		// interp_dispatch_prop_read_test.go.
		//
		// A ticking case charges its tick with fastTick only once its guard
		// has passed, and before it mutates anything; fastTick declines when
		// the tick would exhaust the budget or reach a seconds checkpoint, and
		// the instruction then falls through to the generic path, which runs
		// those tests (fastIntBinary-style guards that do the work themselves
		// refund the tick when they fall through). Nothing here can set
		// vm.yielded (only suspend/fork/builtin paths do), so the yield check
		// is skipped safely. The compiler emits only the *_WIDE control-flow
		// forms; narrow forms stay on the generic path.
		for {
			if opTagging {
				tag.set(cur, ip)
			}
			op = bytecode.OpCode(code[ip])
			switch fastKinds[op] {
			case fkImm:
				vm.Push(types.NewInt(int64(bytecode.GetImmediateValue(op))))
				ip++
				continue
			case fkPushInt:
				vm.Push(types.NewInt(int64(binary.BigEndian.Uint64(code[ip+1 : ip+9]))))
				ip += 9
				continue
			case fkSetVar:
				if vm.fastTick() {
					idx := code[ip+1]
					vm.releaseLocal(locals[idx])
					cur.setLocal(int(idx), vm.Pop())
					ip += 2
					continue
				}
			case fkSetLocal:
				idx := code[ip+1]
				vm.releaseLocal(locals[idx])
				cur.setLocal(int(idx), vm.Pop())
				ip += 2
				continue
			case fkAdd:
				if vm.SP >= 2 {
					a, b := vm.Stack[vm.SP-2], vm.Stack[vm.SP-1]
					if a.Type() == types.TYPE_INT && b.Type() == types.TYPE_INT {
						if vm.fastTick() {
							vm.Stack[vm.SP-2] = types.NewInt(a.Int() + b.Int())
							vm.SP--
							ip++
							continue
						}
					} else if a.Type() == types.TYPE_STR && b.Type() == types.TYPE_STR {
						if vm.Builtins.CheckStringLengthForTask(vm.Context, a.Len()+b.Len()) == types.E_NONE && vm.fastTick() {
							vm.replaceTop2(a.StrAppend(b))
							ip++
							continue
						}
					} else if a.Type() == types.TYPE_FLOAT && b.Type() == types.TYPE_FLOAT {
						// Same finite-result rule as executeAdd; NaN/Inf falls
						// through so the generic path raises E_FLOAT.
						if r := a.Float() + b.Float(); !math.IsNaN(r) && !math.IsInf(r, 0) && vm.fastTick() {
							vm.Stack[vm.SP-2] = types.NewFloat(r)
							vm.SP--
							ip++
							continue
						}
					}
				}
			case fkSub, fkMul, fkDiv, fkMod, fkBitAnd, fkBitOr, fkBitXor, fkShl, fkShr, fkPow, fkLt, fkGt, fkLe, fkGe:
				// Kept out of line: inlining these grew executeLoop's body enough
				// to cost the core int loops 6-10% (layout, not frame size). A
				// small call is still far cheaper than the trip through Execute.
				if vm.fastTick() {
					if vm.fastIntBinary(fastKinds[op]) || vm.fastFloatBinary(fastKinds[op]) {
						ip++
						continue
					}
					vm.Ticks--
				}
			case fkEq, fkNe:
				if vm.SP >= 2 && vm.fastTick() {
					vm.fastEqual(op == bytecode.OP_EQ)
					ip++
					goto tested
				}
			case fkNot:
				if vm.SP > 0 && vm.fastTick() {
					i := vm.SP - 1
					vm.Stack[i] = types.NewInt(boolInt(!vm.Stack[i].Truthy()))
					ip++
					goto tested
				}
			case fkNeg, fkBitNot:
				if vm.SP > 0 {
					i := vm.SP - 1
					if v := vm.Stack[i]; v.Type() == types.TYPE_INT && vm.fastTick() {
						if op == bytecode.OP_BITNOT {
							vm.Stack[i] = types.NewInt(^v.Int())
						} else {
							vm.Stack[i] = types.NewInt(-v.Int())
						}
						ip++
						continue
					}
				}
			case fkDup:
				if vm.SP > 0 {
					if code[ip+1] == byte(bytecode.OP_SCATTER) {
						if width := vm.fastScatter(cur, code, ip+1); width != 0 {
							ip += 1 + width
							continue
						}
					}
					vm.Push(vm.Stack[vm.SP-1])
					ip++
					continue
				}
			case fkCallBuiltin:
				if code[ip+2] == 1 && vm.fastUnaryBuiltinOpcode(cur, code, ip) {
					ip += 3
					continue
				}
				// Every other call runs what the generic path runs for
				// OP_CALL_BUILTIN, minus its opcode tests and the trip through
				// Execute: a call ends the read-only property interval, charges
				// its ticks with the canonical PC stored, and finishes on the
				// shared executed tail (errors, yields, budget).
				propertyMask = 0
				cur.IP = ip + 1
				ticks = bytecode.DynamicTicks(op, code, ip)
				switch vm.chargeTicks(ticks) {
				case ticksExhausted:
					goto tickLimit
				case secondsExhausted:
					goto secondsLimit
				}
				vm.syncContextTicks()
				err = vm.executeCallBuiltin(int(vm.FetchByte()))
				goto executed
			case fkIndex, fkIndexKeyed:
				if op == bytecode.OP_INDEX_KEYED && (vm.SP < 3 || vm.Peek(2).Type() != types.TYPE_OBJ) {
					break
				}
				if vm.fastTick() {
					if vm.fastListIndex() {
						ip++
						if op == bytecode.OP_INDEX_KEYED {
							// The extra receiver is needed only for map dependencies.
							vm.replaceTop2(vm.Peek(0))
							ip += 2
						}
						continue
					}
					vm.Ticks--
				}
			case fkForListLoad:
				if vm.fastForListLoad(cur, code, ip) {
					ip += 5
					continue
				}
			case fkForListLoadValue:
				if vm.loadIterationValue(cur, int(code[ip+1]), int(code[ip+2]), int(code[ip+3])) == nil {
					ip += 4
					continue
				}
			case fkForListColumns:
				if vm.loadColumns(cur, int(code[ip+1]), int(code[ip+2]), int(code[ip+3]), int(code[ip+4]), int(code[ip+5])) == nil {
					ip += 6
					continue
				}
			case fkGetDynamic:
				if vm.SP >= 2 && vm.Peek(0).Type() == types.TYPE_STR && vm.Peek(1).Type() == types.TYPE_OBJ && cur.Program.PropertyUses[ip] == nil {
					name := vm.Peek(0).Str()
					if vm.Context != nil && !bytecode.IsBuiltinPropertyName(name) && vm.Context.StoreTxn.CanReusePropertyRead() && vm.Store != nil && vm.fastTick() {
						if value, ok := vm.Context.StoreTxn.CachedProperty(vm.Peek(1).ID(), name, vm.Context.Programmer); ok {
							vm.replaceTop2(value)
							ip++
							continue
						}
						vm.Ticks--
					}
				}
			case fkGetProp:
				slot := ip % len(properties)
				if propertyMask&(1<<slot) != 0 && properties[slot].hit(vm, cur, ip) {
					ip += 2
					if op == bytecode.OP_GET_PROP_WIDE {
						ip++
					}
					continue
				}
				if end := vm.stagedRead(cur, ip, op); end != 0 {
					ip = end
					continue
				}
			case fkLogical:
				if vm.SP > 0 && vm.fastTick() {
					if vm.Peek(0).Truthy() == (op == bytecode.OP_OR_WIDE) {
						ip += wideOperand(code, ip+1)
					} else {
						vm.SP--
					}
					ip += 5
					continue
				}
			case fkPop:
				if vm.SP > 0 {
					vm.SP--
					ip++
					continue
				}
			case fkTryFinally:
				if vm.fastTick() {
					cur.pushFinally(wideOperand(code, ip+1), vm.SP)
					ip += 5
					continue
				}
			case fkEndFinally:
				if cur.endFinallyNormal(wideOperand(code, ip+1)) {
					ip += 5
					continue
				}
			case fkJump:
				ip += 5 + wideOperand(code, ip+1)
				continue
			case fkJumpIfFalse:
				if vm.SP > 0 && vm.fastTick() {
					vm.SP--
					next := ip + 5
					if !vm.Stack[vm.SP].Truthy() {
						next += wideOperand(code, ip+1)
					}
					ip = next
					continue
				}
			case fkForRangeCheck, fkForListCheck:
				if op == bytecode.OP_FOR_RANGE_CHECK_WIDE && len(code)-ip >= 26 &&
					(bytecode.OpCode(code[ip+21]) == bytecode.OP_STRING_APPEND ||
						bytecode.OpCode(code[ip+22]) == bytecode.OP_STRING_APPEND) &&
					scalarRangeNumericTarget(cur, code, ip) &&
					vm.fastRangeAdd(cur, code, ip) {
					continue
				}
				if op == bytecode.OP_FOR_RANGE_CHECK_WIDE && len(code)-ip >= 34 &&
					bytecode.OpCode(code[ip+21]) == bytecode.OP_GET_VAR && code[ip+22] == code[ip+10] &&
					(bytecode.OpCode(code[ip+24]) == bytecode.OP_MOD ||
						bytecode.OpCode(code[ip+25]) == bytecode.OP_MOD ||
						bytecode.OpCode(code[ip+32]) == bytecode.OP_MOD) &&
					vm.fastRangeIndex(cur, code, ip) {
					continue
				}
				a, b := locals[code[ip+1]], locals[code[ip+2]]
				if a.Type() == types.TYPE_INT && b.Type() == types.TYPE_INT {
					if vm.fastTick() {
						next := ip + 7
						if a.Int() > b.Int() {
							next += wideOperand(code, ip+3)
						}
						ip = next
						continue
					}
				}
			case fkForRangeNext:
				// The MaxInt64 end-bound lowering and object ranges stay generic.
				vi := code[ip+1]
				if a := locals[vi]; a.Type() == types.TYPE_INT && a.Int() < math.MaxInt64 {
					locals[vi] = types.NewInt(a.Int() + 1)
					ip += 7 - wideOperand(code, ip+3)
					continue
				}
			case fkLoop:
				ip += 5 - wideOperand(code, ip+1)
				if code[ip] == byte(bytecode.OP_FOR_RANGE_CHECK_WIDE) {
					// For an ordinary, unbatched body, reuse only the decoded
					// header. Execute the check and induction step once per trip.
					if !opTagging && loop.header && loop.ticks == 0 && loop.pc == ip && loop.program == cur.Program {
						a, b := locals[loop.next], locals[loop.end]
						if a.IsInt() && b.IsInt() && a.Int() <= b.Int() && a.Int() < math.MaxInt64 &&
							!locals[loop.visible].CouldHoldFinalizable() && vm.fastTick() {
							locals[loop.visible] = a
							locals[loop.next] = types.NewInt(a.Int() + 1)
							ip += 18
						}
						continue
					}
					loop.run(vm, cur, ip)
				}
				continue
			case fkSplice:
				if vm.SP > 0 && vm.Stack[vm.SP-1].Type() == types.TYPE_LIST && vm.fastTick() {
					ip++
					continue
				}
			case fkTryExcept:
				if width := vm.fastTryExcept(cur, code, ip); width != 0 {
					ip += width
					continue
				}
			case fkEndExcept:
				if left := len(cur.ExceptStack) - bytecode.ExceptClauseCount(code[ip+1]); left >= 0 {
					cur.ExceptStack = cur.ExceptStack[:left]
					ip += 2
					continue
				}
			case fkIterPrep:
				if vm.fastListLoopStart(cur, code, ip) {
					ip += listLoopStartWidth
					continue
				}
			case fkIn:
				if vm.fastTick() {
					if vm.fastListMembership() {
						ip++
						goto tested
					}
					vm.Ticks--
				}
			case fkCheckArgs:
				// Tick-free; a prefix below the smallest limit needs nothing else.
				if vm.argsBelowSmallestLimit(int(code[ip+1])) {
					ip += 2
					continue
				}
			case fkKeyedConstant:
				if end := vm.stagedRead(cur, ip, op); end != 0 {
					ip = end
					continue
				}
				// A constant index has no effects between capture and use.
				// Cache only a successful pair. At either tick boundary take
				// the original instructions so saved stacks and PCs agree.
				if ip+8 <= len(code) && code[ip+3] == byte(bytecode.OP_PUSH) &&
					code[ip+5] == byte(bytecode.OP_INDEX_KEYED) &&
					code[ip+1] == code[ip+6] && code[ip+2] == code[ip+7] &&
					vm.Ticks+2 < vm.TickLimit && vm.Ticks&1023 < 1022 {
					slot := ip % len(properties)
					site := &properties[slot]
					if propertyMask&(1<<slot) != 0 && site.hit(vm, cur, ip) {
						vm.Ticks++ // hit charged the property; charge INDEX
						ip += 8
						continue
					}
					propertyMask = 0
					err = vm.readKeyedConstantSite(cur, ip, site)
					if err != nil {
						if cur.IP == ip+8 {
							ip, op = ip+5, bytecode.OP_INDEX_KEYED
						}
						goto executed
					}
					if site.program != nil {
						propertyMask = 1 << slot
					}
					ip = cur.IP
					continue
				}
			case fkGetVar, fkPush:
				var v types.Value
				if op == bytecode.OP_PUSH {
					if code[ip+2] == byte(bytecode.OP_POP) {
						// A statement that is only a literal, as every comment is.
						ip += 3
						continue
					}
					v = cur.Program.Constants[code[ip+1]]
				} else if v = locals[code[ip+1]]; v.IsUnbound() {
					if cur.argsOnStack && int(code[ip+1])+1 == cur.Program.BuiltinSlots.Args &&
						ip+3 < len(code) && code[ip+3] == byte(bytecode.OP_INDEX) && bytecode.IsImmediateInt(bytecode.OpCode(code[ip+2])) {
						i := bytecode.GetImmediateValue(bytecode.OpCode(code[ip+2]))
						if i > 0 && i <= len(cur.Args) && vm.fastTick() {
							vm.Push(cur.Args[i-1])
							ip += 4
							continue
						}
					} else if cur.argsOnStack && int(code[ip+1])+1 == cur.Program.BuiltinSlots.Args &&
						cur.Program.FrameBindings&bytecode.DirectArgs != 0 {
						if next := vm.scatterDeferredArgs(cur, ip); next != 0 {
							ip = next
							continue
						}
					}
					break
				}
				if !opTagging && op == bytecode.OP_GET_VAR && code[ip+2] == byte(bytecode.OP_POP) &&
					(v.Type() == types.TYPE_LIST || v.Type() == types.TYPE_MAP) {
					a := &assignments[(ip>>1)%len(assignments)]
					if end := a.executeLocal(vm, cur, ip, v); end != 0 {
						propertyMask = 0
						ip = end
						continue
					}
				}
				// Fuse receivers in the interpreter only. Canonical
				// bytecode remains intact for coverage and saved continuations.
				if !opTagging && code[ip+2] == byte(bytecode.OP_SET_LOCAL) && v.Type() == types.TYPE_OBJ {
					if end := assignments[((ip+2)>>1)%len(assignments)].execute(vm, cur, ip+2, v); end != 0 {
						propertyMask = 0
						ip = end
						continue
					}
				}
				vm.Push(v)
				ip += 2
				if opTagging {
					tag.set(cur, ip)
				}
				op = bytecode.OpCode(code[ip])
				if op == bytecode.OP_GET_PROP {
					slot := ip % len(properties)
					if propertyMask&(1<<slot) != 0 && properties[slot].hit(vm, cur, ip) {
						ip += 2
						continue
					}
					if end := vm.stagedRead(cur, ip, op); end != 0 {
						ip = end
						continue
					}
					goto generic
				}
				if op != bytecode.OP_CALL_VERB {
					continue
				}
				fallthrough
			case fkCallVerb:
				// Frame changes bypass the generic property-site invalidation.
				propertyMask = 0
				// The ordinary call cannot yield. Charge before touching
				// operands and keep the canonical call PC for any exception.
				cur.IP = ip + 1
				ticks = bytecode.DynamicTicks(op, code, ip)
				switch vm.chargeTicks(ticks) {
				case ticksExhausted:
					goto tickLimit
				case secondsExhausted:
					goto secondsLimit
				}
				if err = vm.executeCallVerb(op, runningCall); err != nil {
					vm.syncContextTicks()
					goto executed
				}
				continue dispatch
			case fkReturn:
				propertyMask = 0
				// A builtin continuation can itself call, yield or raise.
				if cur.MoveContinuation == nil && cur.RecycleContinuation == nil {
					cur.IP = ip + 1
					value := types.NewInt(0)
					if op == bytecode.OP_RETURN {
						value = vm.Pop()
					}
					if err = vm.Return(value); err != nil {
						goto executed
					}
					continue dispatch
				}
			case fkMakeList:
				if width := vm.fastListPair(cur, code, ip); width != 0 {
					ip += width
					continue
				}
				if count := code[ip+1]; count == 0 {
					vm.Push(types.NewEmptyList())
					ip += 2
					continue
				} else if count == 1 && vm.SP > 0 && vm.fastTick() {
					i := vm.SP - 1
					vm.Stack[i] = types.NewSingletonList(vm.Stack[i])
					ip += 2
					continue
				}
			}
			break
		tested:
			// An integer is on top of the stack. Most tests feed an if, so take
			// its branch here instead of dispatching again.
			if code[ip] == byte(bytecode.OP_JUMP_IF_FALSE_WIDE) && vm.fastTick() {
				vm.SP--
				next := ip + 5
				if vm.Stack[vm.SP].Int() == 0 {
					next += wideOperand(code, ip+1)
				}
				ip = next
			}
		}

	generic:
		cur.materializeArgs(op)
		// GENERIC PATH. The instruction at ip was declined by the fast path;
		// write the local ip back first (see IP WRITE-BACK above). An OP_TICKS
		// prefix replaces the next instruction's default charge.
		// Static misses can populate a different site. Calls, writes and
		// checkpoint callbacks end the entire read-only interval.
		if propertyMask != 0 && (fastKinds[op] != fkGetProp || vm.Ticks&1023 == 1023) {
			propertyMask = 0
		}
		cur.IP = ip + 1
		if op == bytecode.OP_TICKS {
			ticks = bytecode.PrefixTicks(code[ip+1])
			zeroTickPrefix = ticks == 0
			op = bytecode.OpCode(code[ip+2])
			cur.IP = ip + 3
		} else if kind := bytecode.TickKind(op); kind != bytecode.TickDynamic {
			ticks = bytecode.StaticTicks(kind)
		} else {
			ticks = bytecode.DynamicTicks(op, code, ip)
		}
		if ticks != 0 {
			switch vm.chargeTicks(ticks) {
			case ticksExhausted:
				goto tickLimit
			case secondsExhausted:
				goto secondsLimit
			}
		}
		vm.syncContextTicks()
		if op == bytecode.OP_MAKE_MAP && vm.tryBatchMapLiteral(cur) {
			continue
		}
		switch op {
		case bytecode.OP_GET_PROP, bytecode.OP_GET_PROP_WIDE:
			slot := (cur.IP - 1) % len(properties)
			site := &properties[slot]
			site.program = nil
			err = vm.readPropertySite(site, op == bytecode.OP_GET_PROP_WIDE)
			if site.program == nil {
				propertyMask = 0
			} else {
				propertyMask |= 1 << slot
			}
		case bytecode.OP_RETURN:
			err = vm.Return(vm.Pop())
		case bytecode.OP_RETURN_NONE:
			err = vm.Return(types.NewInt(0))
		default:
			err = vm.execute(op, zeroTickPrefix)
		}
	executed:
		if err != nil {
			reraised := false
			switch abort := err.(type) {
			case reraisedError:
				err, reraised = abort.err, true
			case secondsAbort:
				// A size limit without max_concat_catchable: the task ran out of
				// seconds, whatever its d flag.
				goto secondsLimit
			case unreportedAbort:
				// Not an error of this verb, whatever its d flag: the task is
				// already ending. Only an uncaught error runs finally.
				handled, _, _ := vm.handleErrorWithReason(abort)
				if vm.yielded {
					return vm.yieldResult
				}
				if handled {
					continue
				}
				return types.Result{Flow: types.FlowException, Val: types.None, Unreported: true}
			}
			// A non-debug verb uses the error as the instruction's value.
			// An UNWIND_JUMP never falls through (bytecode/verify.go successors),
			// so the instruction after a failed one may be unverified, or verified
			// at another stack height; its error must unwind instead.
			frame := vm.CurrentFrame()
			if frame != nil && !frame.VerbDebug && op != bytecode.OP_UNWIND_JUMP && !reraised {
				vm.recoverNonDebugInstruction(frame, code, ip, err)
				continue
			}

			stackSnapshot := vm.uncaughtStackSnapshot(err)
			// Handle error
			handled, exceptionValue, reason := vm.handleErrorWithReason(err)
			if !handled {
				// Extract error code, preferring the typed MooError
				var errCode types.ErrorCode
				if mooErr, ok := err.(MooError); ok {
					errCode = mooErr.Code
				} else if vmErr, ok := err.(VMException); ok {
					errCode = vmErr.Code
				} else {
					errCode = errorCode(err)
					if errCode == types.E_NONE {
						errCode = types.E_EXEC
					}
				}
				return types.Result{
					Flow:      types.FlowException,
					Error:     errCode,
					Reason:    outwardExceptionReason(errCode, reason),
					Val:       exceptionValue,
					CallStack: stackSnapshot,
				}
			}
			if stackSnapshot != nil && vm.uncaughtError != nil {
				// No handler catches it, so a finally body has control.
				vm.uncaughtError.CallStack = stackSnapshot
			}
			switch vm.handlerTick {
			case ticksExhausted:
				goto tickLimit
			case secondsExhausted:
				goto secondsLimit
			}
		}

		// Check if VM yielded (suspend/fork)
		if vm.yielded {
			// Sync line numbers so task_stack() reports accurate lines
			// for suspended tasks.
			vm.syncTaskLineNumbers()
			vm.snapshotTaskRuntimeVariables()
			vm.clearDeadStackSlots()
			return vm.yieldResult
		}

		// Ticks a builtin charged for nested verb work can exhaust the budget
		// after an instruction runs; that only matters at an instruction that
		// tests the budget.
		if ticks != 0 && vm.Ticks >= vm.TickLimit {
			goto tickLimit
		}
		continue

	tickLimit:
		return vm.tickLimitResult()
	}

	// Return result
	if vm.SP > 0 {
		return types.Result{Flow: types.FlowReturn, Val: vm.Pop()}
	}

	return types.Result{Flow: types.FlowReturn, Val: types.NewInt(0)}

secondsLimit:
	return vm.secondsLimitResult()
}

// tickLimitResult aborts the task for an exhausted tick budget.
func (vm *VM) tickLimitResult() types.Result {
	return vm.budgetLimitResult(types.ExceptionReasonTickBudget, "E_MAXREC: tick limit exceeded")
}

// secondsLimitResult aborts the task for an exhausted seconds budget.
func (vm *VM) secondsLimitResult() types.Result {
	return vm.budgetLimitResult(types.ExceptionReasonSecondsBudget, "E_MAXREC: seconds limit exceeded")
}

// budgetLimitResult records the stack the task ran out on, then unwinds it past
// every handler, finishing the builtins whose callbacks it leaves (Toast
// abort_task, execute.cc).
func (vm *VM) budgetLimitResult(reason types.ExceptionReason, message string) types.Result {
	if vm.lookup.set && vm.Context != nil {
		// The verb may have been running, and the stack recorded here gives
		// its receiver, the whole map, to #0:handle_task_timeout.
		vm.Context.StoreTxn.ReadMapKeyedSlotWhole(vm.lookup.id, vm.lookup.name)
	}
	result := types.Result{
		Flow:      types.FlowException,
		Error:     types.E_MAXREC,
		Reason:    reason,
		Val:       types.NewStr(message),
		CallStack: vm.snapshotActivationFrames(vm.CurrentLine()),
	}
	vm.handleErrorWithReason(unreportedAbort{skipFinally: true})
	if vm.yielded {
		return vm.yieldResult
	}
	return result
}

// syncTaskLineNumbers updates the task's CallStack line numbers from the VM's
// current frame IPs.  This must be called before any code that reads
// persisted task.CallStack line numbers (callers() and task_stack()).
func (vm *VM) syncTaskLineNumbers() {
	if vm.Context == nil || vm.Task == nil {
		return
	}
	lineNumbers := make([]int, len(vm.Frames))
	for i, frame := range vm.Frames {
		lineNumbers[i] = frame.SourceLine()
	}
	vm.Task.UpdateCallStackLineNumbers(lineNumbers)
}

// SourceLine reports the instruction that called or suspended this frame.
func (frame *StackFrame) SourceLine() int {
	if frame.Program == nil {
		return 1
	}
	return max(frame.Program.LineForIP(max(frame.IP-1, 0)), 1)
}

// snapshotTaskRuntimeVariables retains locals without allocating MOO maps.
func (vm *VM) snapshotTaskRuntimeVariables() {
	if vm.Task == nil {
		return
	}
	snapshots := make([]*types.RuntimeVariableSnapshot, len(vm.Frames))
	for i, frame := range vm.Frames {
		if frame.Program == nil {
			continue
		}
		snapshots[i] = &types.RuntimeVariableSnapshot{
			Names:    frame.Program.VarNames,
			Values:   frame.copyLocals(),
			Builtins: vm.frameBuiltins(i),
			Cleared:  vm.clearedVariables(frame),
		}
	}
	vm.Task.UpdateCallStackRuntimeVariableSnapshots(snapshots)
}

// recordCoverage notes that the instruction at ip of frame is about to run.
// The landing of a `continue` on a ContinueTargets instruction is not noted:
// Toast's continue goes to the loop header, never through that line.
func (vm *VM) recordCoverage(frame *StackFrame, ip int) {
	if quiet := frame.coverageContinueTarget; quiet != 0 {
		frame.coverageContinueTarget = 0
		if quiet == ip+1 {
			return
		}
	}
	vm.Context.Coverage.Record(frame.Program, ip, frame.VerbLoc, frame.coverageNames(), frame.StoredVerb, frame.CodeInstall, frame.ThisValue)
}

// coverageNames is the verb's names as a coverage key spells them.
func (f *StackFrame) coverageNames() []string {
	if f.StoredVerbNames != nil {
		return f.StoredVerbNames
	}
	return f.CoverageNames
}

// Step executes a single instruction
func (vm *VM) Step() error {
	frame := vm.CurrentFrame()
	if frame == nil {
		return fmt.Errorf("no active frame")
	}

	if frame.IP >= len(frame.Program.Code) {
		// End of program - implicit return 0
		return vm.Return(types.NewInt(0))
	}

	code := frame.Program.Code
	ip := frame.IP
	if vm.Context != nil && vm.Context.Coverage != nil {
		vm.recordCoverage(frame, ip)
	}
	op := bytecode.OpCode(code[ip])
	frame.IP++

	var ticks int64
	var zeroTickPrefix bool
	if op == bytecode.OP_TICKS {
		ticks = bytecode.PrefixTicks(code[ip+1])
		zeroTickPrefix = ticks == 0
		op = bytecode.OpCode(code[ip+2])
		frame.IP = ip + 3
	} else {
		ticks = bytecode.InstructionTicks(op, code, ip)
	}
	vm.chargeTicks(ticks)
	vm.syncContextTicks()

	return vm.executeStep(op, zeroTickPrefix)
}

// Execute dispatches an opcode
func (vm *VM) Execute(op bytecode.OpCode) error {
	return vm.executeStep(op, false)
}

// A protected builtin can push a wrapper with a deferred argument list.
// Publish that list before handing the activation to a single-step caller.
func (vm *VM) executeStep(op bytecode.OpCode, zeroTickPrefix bool) error {
	if frame := vm.CurrentFrame(); frame != nil {
		frame.publishArgs()
	}
	err := vm.execute(op, zeroTickPrefix)
	if frame := vm.CurrentFrame(); frame != nil {
		frame.publishArgs()
	}
	return err
}

func (vm *VM) execute(op bytecode.OpCode, zeroTickPrefix bool) error {
	// Check for immediate integer
	if bytecode.IsImmediateInt(op) {
		val := bytecode.GetImmediateValue(op)
		vm.Push(types.NewInt(int64(val)))
		return nil
	}

	switch op {
	// Stack operations
	case bytecode.OP_PUSH:
		idx := vm.FetchByte()
		vm.Push(vm.CurrentFrame().Program.Constants[idx])

	case bytecode.OP_PUSH_WIDE:
		idx := vm.ReadShort()
		vm.Push(vm.CurrentFrame().Program.Constants[idx])

	case bytecode.OP_POP:
		vm.Pop()

	case bytecode.OP_DUP:
		vm.Push(vm.Peek(0))

	// Variable operations
	case bytecode.OP_WIDE_LOCALS:
		// The widened instruction's tick was charged for the prefix
		// (bytecode.DynamicTicks); it runs with uint16 local operands.
		inner := bytecode.OpCode(vm.FetchByte())
		vm.wideLocals = true
		err := vm.execute(inner, zeroTickPrefix)
		vm.wideLocals = false
		return err

	case bytecode.OP_GET_VAR:
		idx := vm.fetchLocal()
		frame := vm.CurrentFrame()
		val := frame.Locals[idx]
		if val.IsUnbound() {
			if idx < len(frame.Program.VarNames) {
				// Toast's PUSH_X_NOT_FOUND: the value is {#-1, name}.
				name := frame.Program.VarNames[idx]
				return newMooErrorf(types.E_VARNF, "Variable not found: %s", name).withMessage().
					withValue(types.NewList([]types.Value{types.NewObj(types.ObjNothing), types.NewStr(name)}))
			}
			// A compiler temporary (past the named variables) holds a value
			// Toast keeps on its stack, such as the none that ^ or $ push for
			// an empty map as an assignment's index or range bound
			// (execute.cc EOP_FIRST, EOP_LAST); Toast's index and range
			// assignments read it from the stack without OP_PUSH's check.
		}
		vm.Push(val)

	case bytecode.OP_SET_VAR, bytecode.OP_SET_LOCAL:
		idx := vm.fetchLocal()
		frame := vm.CurrentFrame()
		vm.releaseLocal(frame.Locals[idx])
		frame.setLocal(idx, vm.Pop())

	case bytecode.OP_PUSH_INT:
		frame := vm.CurrentFrame()
		value := binary.BigEndian.Uint64(frame.Program.Code[frame.IP : frame.IP+8])
		frame.IP += 8
		vm.Push(types.NewInt(int64(value)))

	// Property operations
	case bytecode.OP_GET_PROP:
		return vm.executeGetProp()
	case bytecode.OP_SET_PROP:
		return vm.executeSetProp()
	case bytecode.OP_GET_PROP_DYNAMIC:
		return vm.executeGetPropDynamic()
	case bytecode.OP_SET_PROP_DYNAMIC:
		return vm.executeSetPropDynamic()
	case bytecode.OP_GET_PROP_WIDE:
		return vm.executeGetPropWide()
	case bytecode.OP_SET_PROP_WIDE:
		return vm.executeSetPropWide()
	case bytecode.OP_GET_PROP_KEYED:
		return vm.executeGetPropKeyed()
	case bytecode.OP_GET_PROP_KEYBASE:
		return vm.executeGetPropKeyBase()
	case bytecode.OP_SET_PROP_KEYED:
		return vm.executeSetPropKeyed()

	// Arithmetic operations
	case bytecode.OP_ADD:
		return vm.executeAdd()
	case bytecode.OP_STRING_APPEND:
		return vm.executeStringAppend()
	case bytecode.OP_SUB:
		return vm.executeSub()
	case bytecode.OP_MUL:
		return vm.executeMul()
	case bytecode.OP_DIV:
		return vm.executeDiv()
	case bytecode.OP_MOD:
		return vm.executeMod()
	case bytecode.OP_POW:
		return vm.executePow()
	case bytecode.OP_NEG:
		return vm.executeNeg()

	// Comparison operations
	case bytecode.OP_EQ:
		return vm.executeEq()
	case bytecode.OP_NE:
		return vm.executeNe()
	case bytecode.OP_LT:
		return vm.executeLt()
	case bytecode.OP_LE:
		return vm.executeLe()
	case bytecode.OP_GT:
		return vm.executeGt()
	case bytecode.OP_GE:
		return vm.executeGe()
	case bytecode.OP_IN:
		return vm.executeIn()

	// Logical operations
	case bytecode.OP_NOT:
		return vm.executeNot()
	case bytecode.OP_AND, bytecode.OP_AND_WIDE:
		return vm.executeAnd(op == bytecode.OP_AND_WIDE)
	case bytecode.OP_OR, bytecode.OP_OR_WIDE:
		return vm.executeOr(op == bytecode.OP_OR_WIDE)

	// Bitwise operations
	case bytecode.OP_BITOR:
		return vm.executeBitOr()
	case bytecode.OP_BITAND:
		return vm.executeBitAnd()
	case bytecode.OP_BITXOR:
		return vm.executeBitXor()
	case bytecode.OP_BITNOT:
		return vm.executeBitNot()
	case bytecode.OP_SHL:
		return vm.executeShl()
	case bytecode.OP_SHR:
		return vm.executeShr()

	// Control flow
	case bytecode.OP_JUMP, bytecode.OP_JUMP_WIDE:
		offset := vm.readControlFlowOperand(op == bytecode.OP_JUMP_WIDE)
		vm.CurrentFrame().IP += offset

	case bytecode.OP_JUMP_IF_FALSE, bytecode.OP_JUMP_IF_FALSE_WIDE:
		offset := vm.readControlFlowOperand(op == bytecode.OP_JUMP_IF_FALSE_WIDE)
		if !vm.Pop().Truthy() {
			vm.CurrentFrame().IP += offset
		}

	case bytecode.OP_JUMP_IF_TRUE, bytecode.OP_JUMP_IF_TRUE_WIDE:
		offset := vm.readControlFlowOperand(op == bytecode.OP_JUMP_IF_TRUE_WIDE)
		if vm.Pop().Truthy() {
			vm.CurrentFrame().IP += offset
		}

	case bytecode.OP_RETURN:
		val := vm.Pop()
		return vm.Return(val)

	case bytecode.OP_LOOP, bytecode.OP_LOOP_WIDE:
		offset := vm.readControlFlowOperand(op == bytecode.OP_LOOP_WIDE)
		vm.CurrentFrame().IP -= offset
	case bytecode.OP_UNWIND_JUMP:
		target, depth := int(vm.ReadWide()), int(vm.ReadShort())
		frame := vm.CurrentFrame()
		if vm.Context != nil && vm.Context.Coverage != nil && frame.Program.IsContinueTarget(target) {
			frame.coverageContinueTarget = target + 1
		}
		stack := append([]types.Value(nil), vm.Stack[frame.BasePointer:vm.SP]...)
		return vm.unwindJump(target, depth, stack)

	case bytecode.OP_FOR_RANGE_CHECK, bytecode.OP_FOR_RANGE_CHECK_WIDE, bytecode.OP_FOR_LIST_CHECK_WIDE:
		// Range-for condition, fused: if Locals[valueVar] > Locals[endVar], jump to exit.
		// Replicates GET_VAR/GET_VAR/LE/JUMP_IF_FALSE using the same compare semantics.
		valueIdx := vm.fetchLocal()
		endIdx := vm.fetchLocal()
		offset := vm.readControlFlowOperand(op != bytecode.OP_FOR_RANGE_CHECK)
		frame := vm.CurrentFrame()
		var checkErr error
		if op != bytecode.OP_FOR_LIST_CHECK_WIDE {
			from, to := frame.Locals[valueIdx], frame.Locals[endIdx]
			if to.Type() != types.TYPE_INT && to.Type() != types.TYPE_OBJ {
				checkErr = typeMismatchError(to.Type(), types.TYPE_INT, types.TYPE_OBJ)
			} else if from.Type() != to.Type() {
				checkErr = typeMismatchError(from.Type(), types.TYPE_INT, types.TYPE_OBJ)
			}
		}
		var cmp int
		if checkErr == nil {
			cmp, checkErr = compareValues(frame.Locals[valueIdx], frame.Locals[endIdx], vm.promoting())
		}
		if checkErr != nil && frame.VerbDebug {
			return checkErr
		}
		if checkErr != nil || cmp > 0 {
			frame.IP += offset
		}

	case bytecode.OP_FOR_RANGE_NEXT, bytecode.OP_FOR_RANGE_NEXT_WIDE:
		// Range-for increment + loop back. At the maximum representable value,
		// lower the end bound instead of overflowing the loop variable. This is
		// how Toast makes a range ending at MAXINT or MAXOBJ terminate.
		valueIdx := vm.fetchLocal()
		endIdx := vm.fetchLocal()
		offset := vm.readControlFlowOperand(op == bytecode.OP_FOR_RANGE_NEXT_WIDE)
		frame := vm.CurrentFrame()
		cur := frame.Locals[valueIdx]
		switch cur.Type() {
		case types.TYPE_INT:
			if cur.Int() < math.MaxInt64 {
				frame.Locals[valueIdx] = types.NewInt(cur.Int() + 1)
			} else {
				end := frame.Locals[endIdx]
				frame.Locals[endIdx] = types.NewInt(end.Int() - 1)
			}
		case types.TYPE_OBJ:
			if cur.ID() < types.ObjID(math.MaxInt64) {
				frame.Locals[valueIdx] = types.NewObj(cur.ID() + 1)
			} else {
				end := frame.Locals[endIdx]
				frame.Locals[endIdx] = types.NewObj(end.ID() - 1)
			}
		default:
			return newMooError(types.E_TYPE, "invalid operands for +")
		}
		frame.IP -= offset

	case bytecode.OP_FOR_LIST_LOAD:
		// for-in element load, fused: value = normalizedList[idx], unwrapping the
		// {value,key} pair when the iteration is over pairs. idx is provably in
		// [1..len] (FOR_RANGE_CHECK gates it), so no bounds-check dispatch needed.
		listIdx := vm.FetchByte()
		elemIdx := vm.FetchByte()
		valueIdx := vm.FetchByte()
		isPairsIdx := vm.FetchByte()
		frame := vm.CurrentFrame()
		list := frame.Locals[listIdx]
		if list.Type() != types.TYPE_LIST {
			return newMooError(types.E_TYPE, "for loop iterator is not a list")
		}
		elem := list.Get(int(frame.Locals[elemIdx].Int()))
		if frame.Locals[isPairsIdx].Truthy() {
			if elem.Type() != types.TYPE_LIST {
				return MooError{Code: types.E_TYPE}
			}
			elem = elem.Get(1)
		}
		vm.releaseLocal(frame.Locals[valueIdx])
		frame.setLocal(int(valueIdx), elem)

	case bytecode.OP_FOR_LIST_LOAD_KV:
		// for-in k,v element load, fused: elem={value,key}=normalizedList[idx];
		// value=elem[1]; index=elem[2]. Elements are always pairs here.
		listIdx := vm.FetchByte()
		elemIdx := vm.FetchByte()
		valueIdx := vm.FetchByte()
		indexIdx := vm.FetchByte()
		frame := vm.CurrentFrame()
		list := frame.Locals[listIdx]
		if list.Type() != types.TYPE_LIST {
			return newMooError(types.E_TYPE, "for loop iterator is not a list")
		}
		pair := list.Get(int(frame.Locals[elemIdx].Int()))
		if pair.Type() != types.TYPE_LIST {
			return MooError{Code: types.E_TYPE}
		}
		vm.releaseLocal(frame.Locals[valueIdx])
		vm.releaseLocal(frame.Locals[indexIdx])
		frame.setLocal(int(valueIdx), pair.Get(1))
		frame.setLocal(int(indexIdx), pair.Get(2))

	case bytecode.OP_RETURN_NONE:
		return vm.Return(types.NewInt(0))

	// Collection operations
	case bytecode.OP_INDEX:
		return vm.executeIndex()
	case bytecode.OP_PUSH_REF:
		return vm.executePushRef()
	case bytecode.OP_INDEX_KEYED:
		return vm.executeIndexKeyed()
	case bytecode.OP_MAPHASKEY_KEYED:
		return vm.executeMaphaskeyKeyed()
	case bytecode.OP_INDEX_SET:
		return vm.executeIndexSet(zeroTickPrefix)
	case bytecode.OP_RANGE:
		return vm.executeRange()
	case bytecode.OP_RANGE_SET:
		return vm.executeRangeSet()
	case bytecode.OP_MAKE_LIST:
		return vm.executeMakeList()
	case bytecode.OP_MAKE_MAP:
		return vm.executeMakeMap()
	case bytecode.OP_CHECK_MAP_LIMIT:
		return vm.executeCheckMapLimit()
	case bytecode.OP_CHECK_ARGS:
		return vm.executeCheckArgs()
	case bytecode.OP_LENGTH:
		return vm.executeLength()
	case bytecode.OP_INDEX_MARKER:
		return vm.executeIndexMarker()
	case bytecode.OP_LIST_RANGE:
		return vm.executeListRange()
	case bytecode.OP_LIST_APPEND:
		return vm.executeListAppend()
	case bytecode.OP_LIST_EXTEND:
		return vm.executeListExtend()
	case bytecode.OP_SPLICE:
		return vm.executeSplice()

	// Scatter assignment
	case bytecode.OP_SCATTER:
		return vm.executeScatter()

	// Iteration preparation
	case bytecode.OP_ITER_PREP:
		mode := vm.FetchByte()
		if mode == bytecode.IterPrepLazy {
			return vm.executeIterPrepColumns(true)
		}
		return vm.executeIterPrep(mode != 0)
	case bytecode.OP_ITER_PREP_COLUMNS:
		return vm.executeIterPrepColumns(false)
	case bytecode.OP_FOR_LIST_LOAD_COLUMNS:
		return vm.executeForListLoadColumns()
	case bytecode.OP_FOR_LIST_LOAD_VALUE:
		return vm.executeForListLoadValue()

	// Builtin calls
	case bytecode.OP_CALL_BUILTIN:
		return vm.executeCallBuiltin(int(vm.FetchByte()))
	case bytecode.OP_CALL_BUILTIN_WIDE:
		return vm.executeCallBuiltin(int(vm.ReadShort()))

	// Verb calls
	case bytecode.OP_CALL_VERB, bytecode.OP_CALL_VERB_DYNAMIC, bytecode.OP_CALL_VERB_WIDE:
		return vm.executeCallVerb(op, steppedCall)

	// Fork
	case bytecode.OP_FORK, bytecode.OP_FORK_WIDE, bytecode.OP_FORK_LOCAL_WIDE:
		return vm.executeFork(op != bytecode.OP_FORK, op == bytecode.OP_FORK_LOCAL_WIDE)

	// Pass (parent verb call)
	case bytecode.OP_PASS:
		return vm.executePass()

	// Exception handling
	case bytecode.OP_TRY_EXCEPT, bytecode.OP_TRY_EXCEPT_WIDE, bytecode.OP_TRY_EXCEPT_LOCAL_WIDE:
		return vm.executeTryExcept(op != bytecode.OP_TRY_EXCEPT, op == bytecode.OP_TRY_EXCEPT_LOCAL_WIDE)
	case bytecode.OP_END_EXCEPT:
		return vm.executeEndExcept()
	case bytecode.OP_TRY_FINALLY, bytecode.OP_TRY_FINALLY_WIDE:
		return vm.executeTryFinally(op == bytecode.OP_TRY_FINALLY_WIDE)
	case bytecode.OP_END_FINALLY, bytecode.OP_END_FINALLY_WIDE:
		return vm.executeEndFinally(op == bytecode.OP_END_FINALLY_WIDE)

	default:
		return fmt.Errorf("unknown opcode: %s (%d)", op.String(), op)
	}

	return nil
}

// CurrentFrame returns the current stack frame
func (vm *VM) CurrentFrame() *StackFrame {
	return vm.frame
}

// CurrentLine returns the source line number for the current instruction pointer.
// Returns 0 if no line information is available.
func (vm *VM) CurrentLine() int {
	frame := vm.CurrentFrame()
	if frame == nil || frame.Program == nil {
		return 0
	}
	// IP has already been incremented past the opcode, so use IP-1
	// to find the line for the instruction being executed.
	ip := frame.IP - 1
	if ip < 0 {
		ip = 0
	}
	return frame.Program.LineForIP(ip)
}

// HandleError handles an error by looking for exception handlers.
// Searches the current frame's ExceptStack first, then unwinds through caller
// frames if no handler is found. This supports cross-frame exception propagation
// for native verb calls.
func (vm *VM) HandleError(err error) (bool, types.Value) {
	handled, value, _ := vm.handleErrorWithReason(err)
	return handled, value
}

// The reason travels with this particular error, never with reusable VM state.
func (vm *VM) handleErrorWithReason(err error) (bool, types.Value, types.ExceptionReason) {
	vm.handlerTick = ticksOK
	errCode := errorCode(err)
	reason := exceptionReason(err)
	exceptionValue := types.None
	var traceDetails types.Value
	if vmErr, ok := asVMException(err); ok {
		exceptionValue = vmErr.Value
		traceDetails = vmErr.TraceDetails
	}
	// An abort has no exception value to build and no handler catches it.
	abort, aborting := err.(unreportedAbort)
	if aborting && vm.uncaughtError != nil {
		errCode = vm.uncaughtError.Error // named by the trace below
	}

	code := raisedCode(errCode, exceptionValue)
	if caught, observe, maxDepth := vm.errorObservation(code); observe && !aborting && (exceptionValue.Type() != types.TYPE_LIST || exceptionValue.Len() != 4) {
		// Resolve the boundary and capture the visible entries before unwinding.
		var details *types.Value
		if caught && maxDepth == 0 {
			details = &traceDetails
		}
		if maxDepth == 0 {
			maxDepth = vm.tracebackBoundary(code)
		}
		traceback := vm.exceptionTraceback(maxDepth, details)

		// Build or augment the 4-element exception value: {code, message, value, traceback}
		if exceptionValue.IsNone() {
			message := errCode.Message()
			value := types.NewInt(0)
			if native, ok := asMooError(err); ok {
				if native.publicDetail {
					message = native.detail()
				}
				value = native.errValue()
			}
			exceptionValue = types.NewList([]types.Value{
				types.NewErr(errCode),
				types.NewStr(message),
				value,
				traceback,
			})
		} else if exceptionValue.Type() == types.TYPE_LIST {
			// raise() produces a 3-element list; append traceback as 4th element.
			elems := make([]types.Value, 0, 4)
			for i := 1; i <= exceptionValue.Len() && i <= 3; i++ {
				elems = append(elems, exceptionValue.Get(i))
			}
			for len(elems) < 3 {
				elems = append(elems, types.NewInt(0))
			}
			elems = append(elems, traceback)
			exceptionValue = types.NewList(elems)
		}
	}

	// Search through frames from top (current) to bottom (initial)
	for len(vm.Frames) > 0 {
		frame := vm.CurrentFrame()
		if frame == nil {
			return false, exceptionValue, reason
		}
		code := raisedCode(errCode, exceptionValue)

		// Search this frame's ExceptStack (innermost handler first). A task that
		// kills itself or exhausts its budget passes over every handler.
		for i := len(frame.ExceptStack) - 1; i >= 0 && !abort.skipFinally; i-- {
			handler := frame.ExceptStack[i]

			if handler.Type == bytecode.HandlerFinally {
				vm.abandonPendingTo(handler.HandlerIP)
				// Finally handler: run the finally block, then re-raise the error.
				// Pop this handler and everything above it.
				frame.ExceptStack = frame.ExceptStack[:i]
				// This cleanup owns the new error; an enclosing cleanup's reason
				// remains below it until control actually leaves that cleanup.
				pending := pendingReason{Kind: task.PendingAbort, FinallyIP: handler.HandlerIP}
				if !aborting {
					if vm.uncaught(code) {
						vm.holdUncaughtError(errCode, exceptionValue, reason)
					} else {
						pending.Kind = task.PendingError
						pending.Error = VMException{Code: errCode, Value: exceptionValue, Reason: reason, TraceDetails: traceDetails}
					}
				}
				frame.PendingReasons = append(frame.PendingReasons, pending)
				vm.rewindSP(handler.StackDepth)
				frame.IP = handler.HandlerIP
				return true, exceptionValue, reason
			}

			if !aborting && vm.handlerMatches(frame, &handler, code) {
				// Found matching except handler - jump to it
				vm.abandonPendingTo(handler.HandlerIP)
				base := i
				if handler.ExceptBase != 0 {
					base = handler.ExceptBase - 1
				}
				frame.ExceptStack = frame.ExceptStack[:base]
				vm.rewindSP(handler.StackDepth)
				frame.IP = handler.HandlerIP
				if vm.Context != nil && vm.Context.Coverage != nil {
					// The error lands on its `except` line.
					vm.Context.Coverage.RecordLine(frame.Program.HandlerLine(handler.HandlerIP), frame.VerbLoc, frame.coverageNames(), frame.StoredVerb, frame.CodeInstall, frame.ThisValue)
				}

				// Store error in variable if specified. For a named except
				// variable this is the handler's OP_PUT in Toast, one tick; a
				// catch expression's compiler temporary (a slot past the named
				// locals) stands for Toast's free exception-tuple push.
				// That OP_PUT tests the budget like any ticking opcode, and
				// does not store when it aborts the task.
				if handler.VarIndex >= 0 {
					if handler.VarIndex < len(frame.Program.VarNames) {
						vm.handlerTick = vm.chargeTicks(1)
					}
					if vm.handlerTick == ticksOK {
						vm.releaseLocal(frame.Locals[handler.VarIndex])
						frame.setLocal(handler.VarIndex, exceptionValue)
					}
				}

				return true, exceptionValue, reason
			}
		}

		// No handler in this frame. If there are caller frames, pop this frame
		// and continue searching. This implements cross-frame exception unwinding.
		if len(vm.Frames) <= 1 {
			if frame.IsVerbCall {
				trace.Exception(frame.This, frame.Verb, errCode)
			}
			// This is the bottom frame — no more frames to unwind into
			return false, exceptionValue, reason
		}

		if frame.IsEvalFrame {
			// Restore context, pop the eval frame, and keep unwinding so the
			// runtime error propagates to eval()'s caller.
			if vm.Context != nil {
				vm.Context.ThisObj = frame.SavedThisObj
				vm.Context.ThisValue = frame.SavedThisValue
				vm.Context.Verb = frame.SavedVerb
				vm.Context.Programmer = frame.SavedProgrammer
				vm.Context.ThreadMode = frame.SavedThreadMode
			}
			if vm.Task != nil {
				vm.Task.PopFrame()
			}
			base := frame.BasePointer
			vm.popFrame() // frame is recycled here; nothing below may read it
			vm.SP = base
			continue
		}

		// Pop the current frame (unwind): reset SP to BasePointer, remove frame.
		// Do NOT push a return value — we're unwinding due to an error.
		// If this was a verb-call frame, restore context and pop activation frame.
		moveContinuation := frame.MoveContinuation
		recycleContinuation := frame.RecycleContinuation
		callbackProgrammer := types.ObjNothing
		if frame.IsVerbCall && vm.Context != nil {
			callbackProgrammer = vm.Context.Programmer
			trace.Exception(frame.This, frame.Verb, errCode)
			vm.Context.ThisObj = frame.SavedThisObj
			vm.Context.ThisValue = frame.SavedThisValue
			vm.Context.Verb = frame.SavedVerb
			vm.Context.Programmer = frame.SavedProgrammer
			vm.Context.ThreadMode = frame.SavedThreadMode

			if vm.Task != nil {
				vm.Task.PopFrame()
			}
		}
		base := frame.BasePointer
		vm.popFrame() // frame is recycled here; nothing below may read it
		vm.SP = base
		if moveContinuation != nil {
			vm.finishMoveAfterUnwind(moveContinuation, callbackProgrammer)
		}
		if recycleContinuation != nil {
			if result := vm.finishRecycleAfterUnwind(recycleContinuation); result.Flow == types.FlowAbortAttempt {
				// Stop unwinding: no handler may run on an abandoned attempt.
				// Callers see the yield and return FlowAbortAttempt.
				vm.abortAttempt()
				return true, exceptionValue, reason
			}
		}
		// Continue searching in the caller frame
	}

	// No frames left
	return false, exceptionValue, reason
}
