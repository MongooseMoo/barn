package vm

import (
	"fmt"
	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/bytecode"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
	"slices"
	"strings"
	"sync"
)

// ForkBodyProgram extracts the fork body sub-program described by a bytecode
// fork record, or returns nil when forkInfo does not carry one.
func ForkBodyProgram(forkInfo *types.ForkInfo) *bytecode.Program {
	if forkInfo == nil {
		return nil
	}
	body, ok := forkInfo.Body.(*bytecode.ForkBody)
	if !ok {
		return nil
	}
	return body.ExtractProgram()
}

// NewForkVM builds the pre-configured VM a forked child's first run executes:
// the extracted fork body with the parent's variables copied in. It is a pure
// function of forkInfo, which is what lets a first run that loses its commit be
// re-executed from scratch exactly like a fresh task. The caller attaches the
// child's Context and Task and starts it with ExecuteLoop. Its backing storage
// can be returned to the VM pool after the child has been detached.
func NewForkVM(store *dbstore.Store, session *builtins.Session, taskID int64, forkInfo *types.ForkInfo, forkProg *bytecode.Program, ticks int64) *VM {
	childVM := AcquireVM(store, session)
	childVM.TickLimit = ticks
	childVM.MaxStackDepth = session.GetMaxStackDepth(store)

	// Set up the child frame with inherited variables
	frame := childVM.PrepareVerbFrame(forkProg,
		forkInfo.ThisObj, forkInfo.Player, forkInfo.Caller,
		forkInfo.Verb, forkInfo.VerbLoc, nil)
	frame.ThisValue = forkInfo.ThisValue
	frame.StoredVerb = forkInfo.StoredVerb
	// Mark as verb-call so syncTaskLineNumbers includes this frame
	// when syncing line numbers to the task's CallStack.
	frame.IsVerbCall = true
	// The child runs with the debug flag the forking activation had, as
	// Toast's do_forked_task runs the activation OP_FORK copied.
	frame.VerbDebug = forkInfo.Debug
	frame.CodeInstall, frame.CoverageNames = forkInfo.CodeInstall, forkInfo.VerbNames

	// Copy inherited variable values from the parent
	for varName, varVal := range forkInfo.Variables {
		SetLocalByName(frame, forkProg, varName, varVal)
	}
	InheritForkEnvironment(frame, forkInfo.Variables)
	if forkInfo.VarName != "" {
		SetLocalByName(frame, forkProg, forkInfo.VarName, types.NewInt(taskID))
	}
	return childVM
}

// InheritForkEnvironment gives a fork child's frame the forking activation's
// args, caller and player variable, which its environment carries under the
// built-in names when the body does not name them.
func InheritForkEnvironment(frame *StackFrame, variables map[string]types.Value) {
	if args, ok := variables["args"]; ok && args.Type() == types.TYPE_LIST {
		frame.Args = splicedArgs(args)
	}
	if caller, ok := variables["caller"]; ok && caller.Type() != types.TYPE_OBJ {
		frame.CallerValue = &caller
	}
	// A body that never names player still passes the forking activation's
	// player variable to the verbs it calls (Toast's fork copies rt_env;
	// call_verb2 reads it for a wizard). Only a value other than the
	// activation's player needs keeping.
	if player, ok := variables["player"]; ok && player.Type() == types.TYPE_OBJ &&
		player.Obj() != frame.Player && frame.Program.BuiltinSlots.Player == 0 {
		inherited := player.Obj()
		frame.PlayerVariable = &inherited
	}
}

// forkDelaySeconds validates a fork statement's delay: E_TYPE unless it is a
// number, E_INVARG when it is negative.
func forkDelaySeconds(delay types.Value) (float64, error) {
	switch delay.Type() {
	case types.TYPE_INT:
		if delay.Int() < 0 {
			return 0, newMooError(types.E_INVARG, "fork delay must be non-negative")
		}
		return float64(delay.Int()), nil
	case types.TYPE_FLOAT:
		if delay.Float() < 0 {
			return 0, newMooError(types.E_INVARG, "fork delay must be non-negative")
		}
		return delay.Float(), nil
	}
	return 0, typeMismatchError(delay.Type(), types.TYPE_INT, types.TYPE_FLOAT)
}

// executeFork handles OP_FORK: evaluate delay, then yield to the execution engine.
//
// Bytecode format: OP_FORK <varIdx:byte> <bodyLen:short> (legacy) or
// OP_FORK_WIDE <varIdx:byte> <bodyLen:uint32> or
// OP_FORK_LOCAL_WIDE <varIdx:uint16> <bodyLen:uint32> (new compilation).
// Stack: [delay] (delay value on top)
//
// Yields a FlowFork result with ForkInfo containing the fork body location,
// delay, and variable name. The execution engine should:
//  1. Create the child task (fork body)
//  2. Call SetForkResult(childTaskID) on the VM
//  3. Call Resume() to continue execution after the fork
//
// The fork variable is NOT set here — it is set by SetForkResult() with the
// actual child task ID assigned by the execution engine.
func (vm *VM) executeFork(wide, wideLocal bool) error {
	var varIdx int
	if wideLocal {
		varIdx = int(vm.ReadShort())
	} else {
		varIdx = int(vm.FetchByte())
	}
	bodyLen := vm.readControlFlowOperand(wide)

	delaySeconds, err := forkDelaySeconds(vm.Pop())
	if err != nil {
		// Toast reports a rejected delay with RAISE_TYPE_MISMATCH or
		// RAISE_ERROR, which push nothing in a verb without the d flag: the
		// fork statement is skipped and execution continues after its body.
		if frame := vm.CurrentFrame(); frame != nil && !frame.VerbDebug {
			frame.IP += bodyLen
			return nil
		}
		return err
	}

	// Resolve variable name from index
	var varName string
	if varIdx > 0 {
		frame := vm.CurrentFrame()
		if varIdx-1 < len(frame.Program.VarNames) {
			varName = frame.Program.VarNames[varIdx-1]
		}
	}

	// Record the fork body's bytecode position for the execution engine.
	// The body starts at the current IP and runs for bodyLen bytes.
	frame := vm.CurrentFrame()
	forkBodyIP := frame.IP
	forkBodyLen := bodyLen

	// Skip over the fork body — the parent continues after the fork
	frame.IP += forkBodyLen

	// Build ForkInfo for the execution engine.
	// Include the parent program and a locals snapshot so the execution engine can
	// create a child VM with the forked bytecode range and variable state.
	localsCopy := make([]types.Value, len(frame.Locals))
	copy(localsCopy, frame.Locals)

	// Populate context fields from the current frame
	thisObj := frame.This
	playerObj := frame.Player
	callerObj := frame.Caller
	verbStr := frame.Verb
	storedVerb := storedVerbName(frame)
	if frame.IsEvalFrame {
		// A fork inherits eval's display name without an eval return continuation.
		storedVerb = "Input to EVAL"
	}
	thisValue := frame.ThisValue

	body := &bytecode.ForkBody{Parent: frame.Program, Offset: forkBodyIP, Length: forkBodyLen}
	forkInfo := &types.ForkInfo{
		Delay:       delaySeconds,
		VarName:     varName,
		Body:        body,
		SourceLines: body.SourceLines(),
		ThisObj:     thisObj,
		ThisValue:   thisValue,
		Player:      playerObj,
		Caller:      callerObj,
		Verb:        verbStr,
		StoredVerb:  storedVerb,
		VerbLoc:     frame.VerbLoc,
		Debug:       frame.VerbDebug,
		VerbNames:   frame.coverageNames(),
		CodeInstall: frame.CodeInstall,
	}
	// Store locals snapshot in Variables map for the execution engine.
	forkInfo.Variables = make(map[string]types.Value, len(frame.Program.VarNames))
	for i, name := range frame.Program.VarNames {
		if i < len(localsCopy) {
			forkInfo.Variables[name] = localsCopy[i]
		}
	}

	// The child inherits the whole environment, as Toast's fork copies the
	// activation's rt_env: the built-in variables the program does not name too.
	builtins := vm.frameBuiltins(len(vm.Frames) - 1)
	for _, name := range types.BuiltinVariableNames {
		present := false
		for _, sourceName := range frame.Program.VarNames {
			if strings.EqualFold(name, sourceName) {
				present = true
				break
			}
		}
		if !present {
			forkInfo.Variables[name] = builtins.Value(name)
		}
	}

	// Yield to the execution engine.

	// The child task holds every value it is handed (types.FinalizerTag).
	if vm.Store != nil {
		vm.Store.MarkFinalizersEscaped(thisValue)
		for _, value := range forkInfo.Variables {
			vm.Store.MarkFinalizersEscaped(value)
		}
	}
	vm.yielded = true
	vm.yieldResult = types.Result{
		Flow:     types.FlowFork,
		ForkInfo: forkInfo,
	}

	return nil
}

// singleExceptCodes holds the codes list of a one-code clause, except (E_TYPE),
// for each code byte, so entering such a try allocates nothing. Handlers only
// read their codes; persistence copies them.
var singleExceptCodes = func() (table [256][1]types.ErrorCode) {
	for i := range table {
		table[i][0] = types.ErrorCode(i)
	}
	return table
}()

// exceptCodeSets interns the codes list of each multi-code clause, keyed by its
// code bytes, so entering such a try, such as `x.p ! E_PROPNF, E_INVIND', does
// not allocate it again. The set of distinct lists is bounded by the programs
// loaded; handlers only read their codes.
var exceptCodeSets struct {
	sync.RWMutex
	m map[string][]types.ErrorCode
}

func multiExceptCodes(raw []byte) []types.ErrorCode {
	exceptCodeSets.RLock()
	codes, ok := exceptCodeSets.m[string(raw)]
	exceptCodeSets.RUnlock()
	if ok {
		return codes
	}
	codes = make([]types.ErrorCode, len(raw))
	for i, b := range raw {
		codes[i] = types.ErrorCode(b)
	}
	exceptCodeSets.Lock()
	if exceptCodeSets.m == nil {
		exceptCodeSets.m = make(map[string][]types.ErrorCode)
	}
	if existing, ok := exceptCodeSets.m[string(raw)]; ok {
		codes = existing
	} else {
		exceptCodeSets.m[string(raw)] = codes
	}
	exceptCodeSets.Unlock()
	return codes
}

// executeTryExcept handles OP_TRY_EXCEPT: push exception handlers onto ExceptStack
func (vm *VM) executeTryExcept(wide, wideLocal bool) error {
	frame := vm.CurrentFrame()
	numClauses := bytecode.ExceptClauseCount(vm.FetchByte())
	// Decode straight onto ExceptStack in source order, then reverse the
	// clauses in place below.
	base := len(frame.ExceptStack)

	for i := 0; i < numClauses; i++ {
		numCodes := int(vm.FetchByte())
		var codes []types.ErrorCode
		if numCodes == 1 {
			codes = singleExceptCodes[vm.FetchByte()][:]
		} else {
			codes = multiExceptCodes(frame.Program.Code[frame.IP : frame.IP+numCodes])
			frame.IP += numCodes
		}

		var varOperand int
		if wideLocal {
			varOperand = int(vm.ReadShort())
		} else {
			varOperand = int(vm.FetchByte())
		}
		varIndex := varOperand - 1 // 0 = no variable -> -1

		// Read handler IP (absolute).
		handlerIP := vm.readControlFlowOperand(wide)

		frame.ExceptStack = append(frame.ExceptStack, bytecode.Handler{
			Type:       bytecode.HandlerExcept,
			HandlerIP:  handlerIP,
			Codes:      codes,
			VarIndex:   varIndex,
			StackDepth: vm.SP,
			ExceptBase: base + 1,
		})
	}

	// Leave them in reverse source order so reverse scan in HandleError honors
	// "first matching except clause wins".
	slices.Reverse(frame.ExceptStack[base:])

	return nil
}

// executeEndExcept handles OP_END_EXCEPT <num_clauses>: pop exactly the
// handlers pushed by the matching OP_TRY_EXCEPT. Popping "while top is
// Except-type" instead of an exact count is wrong whenever a try/except is
// nested inside another try/except's body (e.g. a backtick catch-expression
// evaluated inside an outer try) — closing the inner block would also
// consume the outer block's still-live handlers, since both are
// HandlerExcept-typed with nothing else distinguishing them.
func (vm *VM) executeEndExcept() error {
	frame := vm.CurrentFrame()
	numClauses := bytecode.ExceptClauseCount(vm.FetchByte())
	if numClauses > len(frame.ExceptStack) {
		return fmt.Errorf("internal error: END_EXCEPT wants to pop %d handlers from stack of %d", numClauses, len(frame.ExceptStack))
	}
	frame.ExceptStack = frame.ExceptStack[:len(frame.ExceptStack)-numClauses]
	return nil
}

// executeTryFinally handles OP_TRY_FINALLY: push a finally handler
func (vm *VM) executeTryFinally(wide bool) error {
	vm.CurrentFrame().pushFinally(vm.readControlFlowOperand(wide), vm.SP)
	return nil
}

func (frame *StackFrame) pushFinally(finallyIP, stackDepth int) {
	frame.ExceptStack = append(frame.ExceptStack, bytecode.Handler{
		Type:       bytecode.HandlerFinally,
		HandlerIP:  finallyIP,
		VarIndex:   -1,
		StackDepth: stackDepth,
	})
}

// pendingReason owns the reason for one currently executing cleanup.
type pendingReason struct {
	Kind         task.PendingReasonKind
	FinallyIP    int
	Value        types.Value
	Error        error
	TargetIP     int
	HandlerDepth int
	Stack        []types.Value
}

// holdUncaughtError keeps an error no handler catches while finally bodies
// run, in place of any error already held. Toast keeps it outside the task the
// same way (execute.cc save_handler_info): whatever a finally body does with
// the way out it interrupted, the error stays held until the task suspends,
// ends, or raises another one.
func (vm *VM) holdUncaughtError(code types.ErrorCode, value types.Value, reason types.ExceptionReason) {
	vm.forgetUncaughtError()
	vm.uncaughtError = &types.Result{
		Flow: types.FlowException, Error: code, Reason: outwardExceptionReason(code, reason), Val: value,
	}
}

// forgetUncaughtError drops the held error. It runs when the task suspends,
// because resuming a task starts with none held (execute.cc run_interpreter),
// so a finally body that suspends leaves the task ending with nothing to
// report.
func (vm *VM) forgetUncaughtError() {
	if vm.uncaughtError != nil {
		vm.collectPendingFinalizationsFromValue(vm.uncaughtError.Val)
		vm.uncaughtError = nil
	}
}

// settleUncaughtError is the end of Toast's run_interpreter: a run that ends
// in an abort, whether the unwind finished or a finally body killed the task,
// reports the error held then. A return drops it, and an error or an exhausted
// budget that ended the run itself is reported in its place.
func (vm *VM) settleUncaughtError(result types.Result) types.Result {
	held := vm.uncaughtError
	if held == nil || vm.yielded {
		return result
	}
	if !result.Unreported {
		vm.forgetUncaughtError()
		return result
	}
	vm.uncaughtError = nil
	return *held
}

// endFinallyNormal handles both normal END_FINALLY instructions. After the
// try body, pop only this block's handler. After cleanup, leave any pending
// unwind untouched for executeEndFinally.
func (frame *StackFrame) endFinallyNormal(finallyIP int) bool {
	if n := len(frame.ExceptStack); n > 0 {
		top := &frame.ExceptStack[n-1]
		if top.Type == bytecode.HandlerFinally && top.HandlerIP == finallyIP {
			frame.ExceptStack = frame.ExceptStack[:n-1]
			return true
		}
	}
	return len(frame.PendingReasons) == 0
}

func (vm *VM) executeEndFinally(wide bool) error {
	frame := vm.CurrentFrame()
	finallyIP := vm.readControlFlowOperand(wide)
	if frame.endFinallyNormal(finallyIP) {
		return nil
	}
	count := len(frame.PendingReasons)
	pending := frame.PendingReasons[count-1]
	if pending.FinallyIP != finallyIP {
		return nil
	}
	frame.PendingReasons[count-1] = pendingReason{}
	frame.PendingReasons = frame.PendingReasons[:count-1]
	switch pending.Kind {
	case task.PendingError:
		return reraisedError{pending.Error}
	case task.PendingReturn:
		return vm.Return(pending.Value)
	case task.PendingJump:
		return vm.unwindJump(pending.TargetIP, pending.HandlerDepth, pending.Stack)
	case task.PendingAbort:
		return unreportedAbort{}
	}
	return fmt.Errorf("internal error: invalid pending cleanup reason")
}

// abandonPendingTo cancels only reasons whose cleanup body is being left.
// A loop entirely inside cleanup must preserve the enclosing pending reason.
func (vm *VM) abandonPendingTo(target int) {
	frame := vm.CurrentFrame()
	for index, pending := range frame.PendingReasons {
		if !frame.Program.FinallyContains(pending.FinallyIP, target) {
			for _, dropped := range frame.PendingReasons[index:] {
				vm.collectPendingFinalizationsFromValue(dropped.Value)
				visitErrorValue(dropped.Error, vm.collectPendingFinalizationsFromValue)
				for _, value := range dropped.Stack {
					vm.collectPendingFinalizationsFromValue(value)
				}
			}
			clear(frame.PendingReasons[index:])
			frame.PendingReasons = frame.PendingReasons[:index]
			break
		}
	}
}

func (vm *VM) unwindJump(target, depth int, stack []types.Value) error {
	frame := vm.CurrentFrame()
	if depth < 0 || depth > len(frame.ExceptStack) {
		return fmt.Errorf("internal error: unwind jump retains %d of %d handlers", depth, len(frame.ExceptStack))
	}
	for len(frame.ExceptStack) > depth {
		index := len(frame.ExceptStack) - 1
		handler := frame.ExceptStack[index]
		frame.ExceptStack = frame.ExceptStack[:index]
		if handler.Type == bytecode.HandlerFinally {
			vm.abandonPendingTo(handler.HandlerIP)
			frame.PendingReasons = append(frame.PendingReasons, pendingReason{
				Kind: task.PendingJump, TargetIP: target, HandlerDepth: depth, FinallyIP: handler.HandlerIP, Stack: stack,
			})
			vm.rewindSP(handler.StackDepth)
			frame.IP = handler.HandlerIP
			return nil
		}
	}
	vm.abandonPendingTo(target)
	vm.SP = frame.BasePointer
	for _, value := range stack {
		vm.Push(value)
	}
	frame.IP = target
	return nil
}
