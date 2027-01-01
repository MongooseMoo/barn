package compiler

import "github.com/MongooseMoo/barn/ir"

// NativeValueKind describes one Toast operand's semantic origin. Descriptions
// are compile-time metadata, never instructions to reevaluate an expression.
type NativeValueKind uint8

const (
	NativeExpression NativeValueKind = iota
	NativePropertyName
	NativeListPrefix
	NativeMapPrefix
	NativeLoopContainer
	NativeLoopCursor
	NativeRangeNext
	NativeRangeLimit
	NativeExceptionCodes
	NativeHandlerLabel
	NativeCatchMarker
	NativeFinallyMarker
	NativeFinallyValue
	NativeFinallyReason
)

type NativeValueOrigin struct {
	Kind    NativeValueKind
	Node    ir.Node
	Aux     int
	LabelPC int
}

type NativeControlKind uint8

const (
	NativeCatch NativeControlKind = iota
	NativeExcept
	NativeFinallyBody
	NativeFinallyHandler
	NativeCollectionLoop
	NativeRangeLoop
	NativeWhileLoop
)

type NativeControlOrigin struct {
	Kind       NativeControlKind
	Node       ir.Node
	StackBase  int
	HandlerPCs []int
}

// NativeContinuation is one place Toast can hold an activation paused in a verb
// or builtin it called: a call, or an index operation, which calls a WAIF's
// :_index or :_set_index (execute.cc OP_REF, OP_PUSH_REF and OP_INDEXSET).
type NativeContinuation struct {
	Node ir.Node
	// Assigned is set at the OP_INDEXSET of Node, an index target, to the
	// expression whose value the assignment stores. Toast holds that value as
	// the activation's temporary (OP_PUT_TEMP) until the assignment is done.
	Assigned ir.Expr
	Vector   int
	PC       int
	Stack    []NativeValueOrigin
	Controls []NativeControlOrigin
	// Cleared names the variables Toast holds unbound at this call, because
	// an OP_PUSH_CLEAR in the call's block unbound them.
	// ClearUnknown is set when that depends on the path into the block.
	Cleared      []string
	ClearUnknown bool
}

// nativeSiteKey names a continuation within its source. An index target of a
// nested assignment has two: the read of its collection and the store into it.
type nativeSiteKey struct {
	node  ir.Node
	store bool
}

func (site *NativeContinuation) key() nativeSiteKey {
	return nativeSiteKey{node: site.Node, store: site.Assigned != nil}
}

type NativeVectorLayout struct {
	Vector        int
	Body          []ir.Stmt
	Size          int
	MaxStack      int
	LiteralWidth  int
	ForkWidth     int
	VariableWidth int
	LabelWidth    int
	StackWidth    int
	Continuations []NativeContinuation
	Labels        []NativeLabelOrigin
	Exits         []NativeExit
}

// NativeExit is the operand pair of one break or continue statement's
// EOP_EXIT: the stack depth it unwinds to and the pc it jumps to. Toast saves
// that pair as the value of a finally body the statement entered.
type NativeExit struct {
	Node  ir.Node
	Stack int
	PC    int
}

type NativeLabelKind uint8

const (
	NativeBranchElse NativeLabelKind = iota
	NativeBranchEnd
	NativeLoopTop
	NativeLoopEnd
	NativeHandler
	NativeHandlerEnd
	NativeScatterDefault
	NativeScatterEnd
)

type NativeLabelOrigin struct {
	PC   int
	Node ir.Node
	Kind NativeLabelKind
	Aux  int
}

type NativeProgramLayout struct {
	VariableNames []string
	Vectors       []NativeVectorLayout
	// LiteralBytes is value_bytes() summed over the distinct literals.
	LiteralBytes int
}
