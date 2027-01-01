package compiler

import (
	"fmt"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/ir"
	"github.com/MongooseMoo/barn/types"
)

// compileLiteral compiles a literal value
func (c *lowerer) compileLiteral(n *ir.LiteralExpr) error {
	// Check if it's a small integer that can use immediate opcode
	if n.Kind == ir.LiteralInt {
		c.emitIntLiteral(n.IntValue)
		return nil
	}

	value, err := valueFromLiteral(n)
	if err != nil {
		return err
	}

	// Otherwise push from constant pool
	c.emitConstant(value)
	return nil
}

// builtinConstants maps MOO type constant names to their integer values.
// These are always available in any scope without explicit declaration.
var builtinConstants = types.TypeConstants

// compileIdentifier compiles a variable reference
func (c *lowerer) compileIdentifier(n *ir.IdentifierExpr) error {
	idx := c.declareVariable(n.Name)

	c.emit(bytecode.OP_GET_VAR)
	c.emitLocal(idx)
	return nil
}

// compileUnary compiles a unary expression
func (c *lowerer) compileUnary(n *ir.UnaryExpr) error {
	// Toast folds a negated float literal before constant-pool insertion. This is
	// observable for signed zero: a standalone -0.0 keeps its sign, while an
	// earlier +0.0 constant wins the pool's equality-based zero deduplication.
	if n.Operator == ir.UnaryNegate {
		if literal, ok := ir.NumericLiteral(n); ok {
			return c.compileLiteral(&literal)
		}
	}

	if n.Operator == ir.UnaryNot {
		c.planCondition(n)
	}

	// Compile operand
	if err := c.compileNode(n.Operand); err != nil {
		return err
	}

	// Emit operator
	switch n.Operator {
	case ir.UnaryNegate:
		c.emit(bytecode.OP_NEG)
	case ir.UnaryNot:
		c.emit(bytecode.OP_NOT)
	case ir.UnaryBitwiseNot:
		c.emit(bytecode.OP_BITNOT)
	default:
		return fmt.Errorf("unknown unary operator: %v", n.Operator)
	}

	return nil
}

// compileBinary compiles a binary expression
func (c *lowerer) compileBinary(n *ir.BinaryExpr) error {
	// Short-circuit for && and ||
	if n.Operator == ir.BinaryAnd {
		return c.compileShortCircuitAnd(n)
	}
	if n.Operator == ir.BinaryOr {
		return c.compileShortCircuitOr(n)
	}
	c.planComparison(n)

	// Compile left operand
	if err := c.compileNode(n.Left); err != nil {
		return err
	}

	// Compile right operand
	if err := c.compileNode(n.Right); err != nil {
		return err
	}

	// Emit operator
	switch n.Operator {
	case ir.BinaryAdd:
		c.emit(bytecode.OP_ADD)
	case ir.BinarySubtract:
		c.emit(bytecode.OP_SUB)
	case ir.BinaryMultiply:
		c.emit(bytecode.OP_MUL)
	case ir.BinaryDivide:
		c.emit(bytecode.OP_DIV)
	case ir.BinaryModulo:
		c.emit(bytecode.OP_MOD)
	case ir.BinaryPower:
		c.emit(bytecode.OP_POW)
	case ir.BinaryEqual:
		c.emit(bytecode.OP_EQ)
	case ir.BinaryNotEqual:
		c.emit(bytecode.OP_NE)
	case ir.BinaryLess:
		c.emit(bytecode.OP_LT)
	case ir.BinaryLessEqual:
		c.emit(bytecode.OP_LE)
	case ir.BinaryGreater:
		c.emit(bytecode.OP_GT)
	case ir.BinaryGreaterEqual:
		c.emit(bytecode.OP_GE)
	case ir.BinaryIn:
		c.emit(bytecode.OP_IN)
	case ir.BinaryBitAnd:
		c.emit(bytecode.OP_BITAND)
	case ir.BinaryBitOr:
		c.emit(bytecode.OP_BITOR)
	case ir.BinaryBitXor:
		c.emit(bytecode.OP_BITXOR)
	case ir.BinaryShiftLeft:
		c.emit(bytecode.OP_SHL)
	case ir.BinaryShiftRight:
		c.emit(bytecode.OP_SHR)
	default:
		return fmt.Errorf("unknown binary operator: %v", n.Operator)
	}

	return nil
}

// compileShortCircuitAnd compiles && with short-circuit evaluation
func (c *lowerer) compileShortCircuitAnd(n *ir.BinaryExpr) error {
	// Compile left
	if err := c.compileNode(n.Left); err != nil {
		return err
	}

	// If false, skip right and leave false on stack
	skipJump := c.emitJump(bytecode.OP_AND)

	// Compile right
	if err := c.compileNode(n.Right); err != nil {
		return err
	}

	// Patch jump
	c.patchJump(skipJump)
	return nil
}

// compileShortCircuitOr compiles || with short-circuit evaluation
func (c *lowerer) compileShortCircuitOr(n *ir.BinaryExpr) error {
	// Compile left
	if err := c.compileNode(n.Left); err != nil {
		return err
	}

	// If true, skip right and leave true on stack
	skipJump := c.emitJump(bytecode.OP_OR)

	// Compile right
	if err := c.compileNode(n.Right); err != nil {
		return err
	}

	// Patch jump
	c.patchJump(skipJump)
	return nil
}

// compileTernary compiles a ternary expression
func (c *lowerer) compileTernary(n *ir.TernaryExpr) error {
	// Compile condition
	c.planCondition(n.Condition)
	if err := c.compileNode(n.Condition); err != nil {
		return err
	}

	// Jump to else if false
	elseJump := c.emitJump(bytecode.OP_JUMP_IF_FALSE)

	// Compile then branch
	if err := c.compileNode(n.ThenExpr); err != nil {
		return err
	}

	// Jump over else
	endJump := c.emitJump(bytecode.OP_JUMP)

	// Compile else branch
	c.patchJump(elseJump)
	if c.importLayout != nil {
		c.importLayout.resetBranch(c)
	}
	if err := c.compileNode(n.ElseExpr); err != nil {
		return err
	}

	// Patch end jump
	c.patchJump(endJump)
	return nil
}

// Stub implementations for other compile methods
// These will be completed based on the actual requirements

func (c *lowerer) compileBuiltinCall(n *ir.BuiltinCallExpr) error {
	if c.registry == nil {
		return fmt.Errorf("builtin call compilation requires a builtins registry")
	}
	funcID, ok := c.registry[canonicalIdentifier(n.Name)]
	if !ok && c.unknownCalls {
		if call, known := c.registry[canonicalIdentifier("call_function")]; known {
			return c.compileUnknownCall(n, call)
		}
	}
	if !ok {
		return &UnknownBuiltinError{Name: n.Name, Position: n.Pos}
	}

	// Special-case pass(): emit bytecode.OP_PASS instead of bytecode.OP_CALL_BUILTIN.
	// bytecode.OP_PASS is handled natively by the VM — looks up the parent verb,
	// compiles it to bytecode, and pushes a new frame.
	if canonicalIdentifier(n.Name) == canonicalIdentifier("pass") {
		argc, err := c.compileCallArgs(n.Args)
		if err != nil {
			return err
		}
		c.emit(bytecode.OP_PASS)
		c.callPCs = append(c.callPCs, len(c.program.Code))
		c.emitByte(argc)
		return nil
	}

	if prop, ok := keyedMaphaskeyProperty(n); ok {
		return c.compileKeyedMaphaskey(prop, n.Args[1], funcID)
	}
	c.planPresence(n, funcID)

	argc, err := c.compileCallArgs(n.Args)
	if err != nil {
		return err
	}
	c.emitCallBuiltin(funcID, argc)

	return nil
}

// compileUnknownCall compiles a call to a builtin the server lacks as
// call_function(name, @args). The name lies below the arguments, which are
// compiled as the call itself would compile them, so that a task saved while it
// evaluated one finds its operands in the layout.
func (c *lowerer) compileUnknownCall(n *ir.BuiltinCallExpr, callFunction int) error {
	c.emitConstant(types.NewList([]types.Value{types.NewStr(n.Name)}))
	argc, err := c.compileCallArgs(n.Args)
	if err != nil {
		return err
	}
	if argc != 0xFF {
		c.emit(bytecode.OP_MAKE_LIST)
		c.emitByte(argc)
	}
	c.emit(bytecode.OP_LIST_EXTEND)
	c.emitCallBuiltin(callFunction, 0xFF)
	return nil
}

func (c *lowerer) compileIndex(n *ir.IndexExpr) error {
	c.planNestedRead(n)
	if prop, ok := n.Expr.(*ir.PropertyExpr); ok && prop.Property != "" && !containsIndexBoundary(n.Index) {
		return c.compileKeyedPropertyIndex(prop, n.Index)
	}

	// Compile collection
	if err := c.compileNode(n.Expr); err != nil {
		return err
	}

	// If the index contains ^ or $, set up an index context variable with the collection.
	// Stack: [coll] -> DUP -> [coll, coll] -> SET_VAR -> [coll]
	hasIndexBoundary := containsIndexBoundary(n.Index)
	oldContextVar := c.indexContextVar
	oldBoundaryContext := c.indexBoundaryContext
	if hasIndexBoundary {
		tempIdx := c.acquireTemp("idxctx")
		c.emit(bytecode.OP_DUP)
		c.emitStoreLocal(tempIdx)
		c.indexContextVar = tempIdx
		c.indexBoundaryContext = indexBoundaryIndex
	}

	// Compile index
	if err := c.compileNode(n.Index); err != nil {
		return err
	}

	// Restore previous context
	c.indexContextVar = oldContextVar
	c.indexBoundaryContext = oldBoundaryContext

	// Emit index operation
	c.emit(bytecode.OP_INDEX)
	return nil
}

// compileKeyedPropertyIndex compiles obj.prop[key] with a static name and no
// ^ or $ in key, so the property's value reaches nothing but the index. The
// store can then depend on the one entry when the value is a map. Evaluation
// order, errors and ticks are those of GET_PROP then INDEX.
func (c *lowerer) compileKeyedPropertyIndex(prop *ir.PropertyExpr, index ir.Expr) error {
	if err := c.compileNode(prop.Expr); err != nil {
		return err
	}
	name := uint16(c.addConstant(types.NewStr(prop.Property)))
	c.emitPropertyPlan(prop)
	c.emit(bytecode.OP_GET_PROP_KEYED)
	c.emitShort(name)
	if err := c.compileNode(index); err != nil {
		return err
	}
	c.emitPropertyPlan(prop)
	c.emit(bytecode.OP_INDEX_KEYED)
	c.emitShort(name)
	return nil
}

// keyedMaphaskeyProperty returns obj.prop of maphaskey(obj.prop, key): two
// arguments, neither spliced, the first a property with a static name. That
// call tests one entry of the map, case-insensitively, so the store can depend
// on the entry alone. The three-argument form can ask for a case-sensitive
// match, which depends on how the stored key is spelled; it stays a whole read.
func keyedMaphaskeyProperty(n *ir.BuiltinCallExpr) (*ir.PropertyExpr, bool) {
	if canonicalIdentifier(n.Name) != canonicalIdentifier("maphaskey") || len(n.Args) != 2 {
		return nil, false
	}
	if _, splice := n.Args[1].(*ir.SpliceExpr); splice {
		return nil, false
	}
	prop, ok := n.Args[0].(*ir.PropertyExpr)
	if !ok || prop.Property == "" {
		return nil, false
	}
	return prop, true
}

// compileKeyedMaphaskey compiles maphaskey(obj.prop, key). Evaluation order,
// errors and ticks are those of GET_PROP, key, CALL_BUILTIN: OP_GET_PROP_KEYED
// keeps obj under the value and OP_MAPHASKEY_KEYED, which charges nothing,
// reports the entry and drops obj before the ordinary call.
func (c *lowerer) compileKeyedMaphaskey(prop *ir.PropertyExpr, key ir.Expr, funcID int) error {
	if err := c.compileNode(prop.Expr); err != nil {
		return err
	}
	name := uint16(c.addConstant(types.NewStr(prop.Property)))
	c.emit(bytecode.OP_GET_PROP_KEYED)
	c.emitShort(name)
	if err := c.compileNode(key); err != nil {
		return err
	}
	c.emit(bytecode.OP_MAPHASKEY_KEYED)
	c.emitShort(name)
	c.emitShort(uint16(funcID))
	c.emitCallBuiltin(funcID, 2)
	return nil
}

func (c *lowerer) compileRange(n *ir.RangeExpr) error {
	// Compile collection
	if err := c.compileNode(n.Expr); err != nil {
		return err
	}

	// If start or end contains ^ or $, retain the collection as the index
	// context. bytecode.OP_INDEX_MARKER then preserves the semantic FIRST/LAST operation
	// in bytecode while resolving it against the collection at runtime.
	// Stack: [coll] -> DUP -> [coll, coll] -> SET_VAR -> [coll]
	hasIndexBoundary := containsIndexBoundary(n.Start) || containsIndexBoundary(n.End)
	oldContextVar := c.indexContextVar
	oldBoundaryContext := c.indexBoundaryContext
	if hasIndexBoundary {
		tempIdx := c.acquireTemp("rngctx")
		c.emit(bytecode.OP_DUP)
		c.emitStoreLocal(tempIdx)
		c.indexContextVar = tempIdx
		c.indexBoundaryContext = indexBoundaryRange
	}

	// Compile start
	if err := c.compileNode(n.Start); err != nil {
		return err
	}

	// Compile end
	if err := c.compileNode(n.End); err != nil {
		return err
	}

	// Restore previous context
	c.indexContextVar = oldContextVar
	c.indexBoundaryContext = oldBoundaryContext

	// Emit range operation
	c.emit(bytecode.OP_RANGE)
	return nil
}

func (c *lowerer) compileProperty(n *ir.PropertyExpr) error {
	// Compile the object expression (pushes object onto stack)
	if err := c.compileNode(n.Expr); err != nil {
		return err
	}

	if n.Property != "" {
		// Static property: obj.prop
		c.emitPropertyPlan(n)
		c.emitStaticNameOperation(bytecode.OP_GET_PROP, bytecode.OP_GET_PROP_WIDE, n.Property)
	} else if n.PropertyExpr != nil {
		// Dynamic property: obj.(expr)
		// Compile the property name expression (pushes string onto stack)
		if err := c.compileNode(n.PropertyExpr); err != nil {
			return err
		}
		if plannedName(n.PropertyExpr) {
			c.emitPropertyPlan(n)
		}
		c.emit(bytecode.OP_GET_PROP_DYNAMIC)
	} else {
		return fmt.Errorf("property expression has neither static name nor dynamic expression")
	}

	return nil
}

func (c *lowerer) compileVerbCall(n *ir.VerbCallExpr) error {
	lookup := c.planLookup(n)
	// Compile the object expression (pushes object onto stack)
	if err := c.compileNode(n.Expr); err != nil {
		return err
	}

	// Dynamic verb names are evaluated after the object but before arguments.
	// Hold the name in a temporary so it can still be placed above the finished
	// argument stack for bytecode.OP_CALL_VERB.
	isDynamic := n.Verb == "" && n.VerbExpr != nil
	nameVar := -1
	if isDynamic {
		if err := c.compileNode(n.VerbExpr); err != nil {
			return err
		}
		nameVar = c.acquireTemp("verbcallname")
		c.emitStoreLocal(nameVar)
	}

	argc, err := c.compileCallArgs(n.Args)
	if err != nil {
		return err
	}

	if isDynamic {
		c.emit(bytecode.OP_GET_VAR)
		c.emitLocal(nameVar)
	}

	// Static names use a compact or wide constant operand. Dynamic names have
	// their own opcode, so constant index 255 is never confused with stack mode.
	if isDynamic {
		c.emit(bytecode.OP_CALL_VERB_DYNAMIC)
	} else if n.Verb != "" {
		c.emitStaticNameOperation(bytecode.OP_CALL_VERB, bytecode.OP_CALL_VERB_WIDE, n.Verb)
	} else {
		return fmt.Errorf("verb call has neither static name nor dynamic expression")
	}

	c.callPCs = append(c.callPCs, len(c.program.Code))
	if lookup != nil {
		lookup.Call = len(c.program.Code)
	}
	c.emitByte(argc)

	return nil
}

func (c *lowerer) compileSplice(n *ir.SpliceExpr) error {
	// Compile the expression to splice
	if err := c.compileNode(n.Expr); err != nil {
		return err
	}

	// Emit splice operation
	c.emit(bytecode.OP_SPLICE)
	return nil
}

func (c *lowerer) compileCatch(n *ir.CatchExpr) error {
	// Catch expressions (`expr ! codes => default`) are compiled as a
	// single-clause try/except that leaves the result on the stack. Codes that
	// are not all error literals are evaluated first (prepareExceptCodes).
	//
	// With default:
	//   bytecode.OP_TRY_EXCEPT_LOCAL_WIDE 1 [codes...] [0 = no var:uint16] [handler_ip:uint32]
	//   [expr]
	//   bytecode.OP_END_EXCEPT 1
	//   bytecode.OP_JUMP [end]
	//   handler_ip: [default expr]
	//   end:
	//
	// Without default (return the error value):
	//   bytecode.OP_TRY_EXCEPT_LOCAL_WIDE 1 [codes...] [var+1:uint16] [handler_ip:uint32]
	//   [expr]
	//   bytecode.OP_END_EXCEPT 1
	//   bytecode.OP_JUMP [end]
	//   handler_ip: bytecode.OP_GET_VAR [var]   (error was stored by HandleError)
	//   end:

	// For the no-default case, we need a temp variable to receive the error
	var errVarIdx int
	if n.Default == nil {
		errVarIdx = c.acquireTemp("catch_err")
	}

	codes, err := c.prepareExceptCodes(n, 0, n.IsAny, n.Codes)
	if err != nil {
		return err
	}

	// Emit bytecode.OP_TRY_EXCEPT with 1 clause
	c.emit(bytecode.OP_TRY_EXCEPT_LOCAL_WIDE)
	c.emitByte(1) // 1 clause
	c.program.Code = append(c.program.Code, codes...)

	// Variable index: 0 means no variable, idx+1 means store in local[idx]
	if n.Default == nil {
		c.emitShort(uint16(errVarIdx + 1))
	} else {
		c.emitShort(0) // no variable needed
	}

	// Handler IP placeholder (absolute)
	handlerIPPatch := len(c.program.Code)
	c.emitWide(^uint32(0))

	// Compile the main expression
	if err := c.compileNode(n.Expr); err != nil {
		return err
	}

	// Normal path: pop the except handler
	c.emit(bytecode.OP_END_EXCEPT)
	c.emitByte(1) // 1 clause, matching the bytecode.OP_TRY_EXCEPT above
	if c.importLayout != nil {
		c.importLayout.releaseExceptCodes(c, codes)
	}

	// Jump past the handler body
	endJump := c.emitJump(bytecode.OP_JUMP)

	// Patch handler IP to point here
	handlerIP := c.currentOffset()
	c.patchWide(handlerIPPatch, handlerIP)
	// The handler starts at the catch's entry depth, without the guarded
	// expression's result: the error unwinds the stack to it.
	if c.importLayout != nil {
		c.importLayout.resetBranch(c)
	}

	// Handler body
	if n.Default != nil {
		// Evaluate default expression
		if err := c.compileNode(n.Default); err != nil {
			return err
		}
	} else {
		// No default: return the captured error code (first element of exception list).
		c.emit(bytecode.OP_GET_VAR)
		c.emitLocal(errVarIdx)
		if op, ok := bytecode.MakeImmediateOpcode(1); ok {
			c.emit(op)
		}
		c.emit(bytecode.OP_INDEX)
	}

	// Patch end jump
	c.patchJump(endJump)

	return nil
}

// compileCallArgs compiles a builtin, verb or pass() call's arguments and
// returns the call's argc operand. Toast builds them as a list
// (code_gen.cc generate_arg_list) and holds each prefix after the first
// argument to max_list_value_bytes as it is built.
//
// With a splice Barn builds that list the same way and passes it whole
// (argc 0xFF): the first argument is a singleton (OP_MAKE_LIST 1, Toast's
// unchecked OP_MAKE_SINGLETON_LIST) or a checked-to-be-a-list splice (OP_SPLICE,
// Toast's OP_CHECK_LIST_FOR_SPLICE), and later ones join through
// OP_LIST_APPEND / OP_LIST_EXTEND, which check the limit. The first
// argument's tick is the call's (bytecode.DynamicTicks), so those two carry
// none.
//
// Without one the arguments stay on the stack (argc = their count); the call
// checks them all, and OP_CHECK_ARGS checks the prefix before each later
// argument that could fail or have an effect. A literal cannot, nor can a
// read of a variable a finished top-level assignment bound (it cannot raise
// E_VARNF, and OP_GET_VAR charges no tick), so a check before one may wait for
// the next: prefixes only grow.
func (c *lowerer) compileCallArgs(args []ir.Expr) (byte, error) {
	// The argument count is one byte with 0xFF meaning "a list on the stack".
	// More than maxStackArgs arguments are built as that list, the way Toast
	// builds every argument list, so a call may have any number of them.
	if hasSpliceArgs(args) || len(args) > maxStackArgs {
		for i, arg := range args {
			splice, spliced := arg.(*ir.SpliceExpr)
			expr := arg
			if spliced {
				expr = splice.Expr
			}
			if err := c.compileNode(expr); err != nil {
				return 0, err
			}
			switch {
			case i == 0 && spliced:
				c.emitTicks(0)
				c.emit(bytecode.OP_SPLICE)
			case i == 0:
				c.emitTicks(0)
				c.emit(bytecode.OP_MAKE_LIST)
				c.emitByte(1)
			case spliced:
				c.emit(bytecode.OP_LIST_EXTEND)
			default:
				c.emit(bytecode.OP_LIST_APPEND)
			}
		}
		return 0xFF, nil
	}
	for i, arg := range args {
		if i >= 2 && !c.cannotFailOrAct(arg) {
			c.emit(bytecode.OP_CHECK_ARGS)
			c.emitByte(byte(i))
		}
		if err := c.compileNode(arg); err != nil {
			return 0, err
		}
	}
	return byte(len(args)), nil
}

// maxStackArgs is the most call arguments passed one by one on the stack.
const maxStackArgs = 254

// cannotFailOrAct reports whether evaluating arg can neither raise nor have
// an effect: a literal, or a variable that is surely bound.
func (c *lowerer) cannotFailOrAct(arg ir.Expr) bool {
	switch e := arg.(type) {
	case *ir.LiteralExpr:
		return true
	case *ir.IdentifierExpr:
		return c.bound[canonicalIdentifier(e.Name)]
	}
	return false
}

// hasSpliceArgs checks if any argument in a list is a splice expression.
func hasSpliceArgs(args []ir.Expr) bool {
	for _, arg := range args {
		if _, ok := arg.(*ir.SpliceExpr); ok {
			return true
		}
	}
	return false
}

// compileList compiles a list literal incrementally, as Toast does: the first
// element becomes a singleton list (OP_MAKE_SINGLETON_LIST, one tick) or, when
// spliced, is checked to be a list (OP_CHECK_LIST_FOR_SPLICE, one tick); later
// elements are appended or spliced tick-free.
func (c *lowerer) compileList(n *ir.ListExpr) error {
	if len(n.Elements) == 0 {
		c.emit(bytecode.OP_MAKE_LIST)
		c.emitByte(0)
		return nil
	}
	if splice, ok := n.Elements[0].(*ir.SpliceExpr); ok {
		if err := c.compileNode(splice.Expr); err != nil {
			return err
		}
		c.emit(bytecode.OP_SPLICE)
	} else {
		if err := c.compileNode(n.Elements[0]); err != nil {
			return err
		}
		c.emit(bytecode.OP_MAKE_LIST)
		c.emitByte(1)
	}

	for _, elem := range n.Elements[1:] {
		if splice, ok := elem.(*ir.SpliceExpr); ok {
			// Splice: compile inner expression, then extend
			if err := c.compileNode(splice.Expr); err != nil {
				return err
			}
			c.emit(bytecode.OP_LIST_EXTEND)
		} else {
			// Regular element: compile, then append
			if err := c.compileNode(elem); err != nil {
				return err
			}
			c.emit(bytecode.OP_LIST_APPEND)
		}
	}

	return nil
}

// compileListRange compiles a range list: {start..end}
// Emits: [start] [end] bytecode.OP_LIST_RANGE
// VM handler builds the list at runtime.
func (c *lowerer) compileListRange(n *ir.ListRangeExpr) error {
	// Compile start expression
	if err := c.compileNode(n.Start); err != nil {
		return err
	}

	// Compile end expression
	if err := c.compileNode(n.End); err != nil {
		return err
	}

	// Emit bytecode.OP_LIST_RANGE: pops end, start; pushes {start..end} list
	c.emit(bytecode.OP_LIST_RANGE)
	return nil
}

// compileMap compiles a map literal: [key -> value, ...]
func (c *lowerer) compileMap(n *ir.MapExpr) error {
	// Build map incrementally in a temp local via bytecode.OP_INDEX_SET.
	// Toast's OP_MAP_CREATE / OP_MAP_INSERT are tick-free.
	// The zero-tick prefix also selects the MAP_INSERT type error.
	tmp := c.acquireTemp("maplit")
	c.emit(bytecode.OP_MAKE_MAP)
	c.emitByte(0)
	c.emitStoreLocal(tmp)

	for _, pair := range n.Pairs {
		// bytecode.OP_INDEX_SET pops index first, then value.
		if err := c.compileNode(pair.Value); err != nil {
			return err
		}
		if err := c.compileNode(pair.Key); err != nil {
			return err
		}
		c.emitTicks(0)
		c.emit(bytecode.OP_INDEX_SET)
		c.emitLocal(tmp)
	}

	c.emit(bytecode.OP_GET_VAR)
	c.emitLocal(tmp)
	c.emit(bytecode.OP_CHECK_MAP_LIMIT)
	return nil
}
