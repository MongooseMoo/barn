package compiler

import (
	"encoding/binary"
	"fmt"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/ir"
	"github.com/MongooseMoo/barn/types"
)

// barnImportValue describes an existing value; it never reevaluates MOO code.
type barnImportValue struct {
	origin     NativeValueOrigin
	literal    types.Value
	isLiteral  bool
	projection uint8
}

const (
	importIdentity uint8 = iota
	importValues
	importKeys
	importLength
	importCursor
)

type barnImportCall struct {
	IP       int
	Stack    []barnImportValue
	Locals   map[int]barnImportValue
	Handlers []barnImportHandler
}

type barnImportHandler struct {
	Node       ir.Node
	SetupIP    int
	StackDepth int
}

type barnImportNode struct {
	node     ir.Node
	stack    []barnImportValue
	handlers []barnImportHandler
}

// barnImportLayout observes the instructions the existing lowerer emits. The
// verifier's authoritative stack effects also drive this symbolic value stack.
type barnImportLayout struct {
	nodes       []barnImportNode
	stack       []barnImportValue
	locals      map[int]barnImportValue
	localOwners map[int]ir.Node
	calls       map[nativeSiteKey]barnImportCall
	// forkDepths holds, per fork statement in code order, the operands the
	// enclosing code holds while its body runs; a forked task starts without them.
	forkDepths []int
	handlers   []barnImportHandler
	// finallys holds the address of each try statement's OP_TRY_FINALLY_WIDE,
	// and exits that of each break or continue statement's OP_UNWIND_JUMP.
	finallys    map[ir.Node]int
	exits       map[ir.Node]int
	pending     int
	pendingNode ir.Node
	err         error
}

func newBarnImportLayout() *barnImportLayout {
	return &barnImportLayout{
		locals: make(map[int]barnImportValue), localOwners: make(map[int]ir.Node),
		calls: make(map[nativeSiteKey]barnImportCall), pending: -1,
		finallys: make(map[ir.Node]int), exits: make(map[ir.Node]int),
	}
}

// markListPrefix names the operand on top of the stack as list's prefix after
// its first element.
func (s *barnImportLayout) markListPrefix(c *lowerer, list *ir.ListExpr) {
	s.flush(c)
	if len(s.stack) != 0 {
		s.stack[len(s.stack)-1] = barnImportValue{origin: NativeValueOrigin{Kind: NativeListPrefix, Node: list, Aux: 1}}
	}
}

// markExceptionCodes names the operand on top of the stack as the evaluated
// codes of owner's clause, which Toast holds as that clause's codes operand
// (nativeVector.codes) while Barn keeps them in a compiler temporary.
func (s *barnImportLayout) markExceptionCodes(c *lowerer, owner ir.Node, clause int) {
	s.flush(c)
	if len(s.stack) != 0 {
		s.stack[len(s.stack)-1] = barnImportValue{origin: NativeValueOrigin{Kind: NativeExceptionCodes, Node: owner, Aux: clause}}
	}
}

// releaseExceptCodes ends the life of the compiler temporary holding computed
// codes (prepareExceptCodes) once the guarded body is done. Handler bodies run
// after dispatch, where Toast has unwound the codes operand, so a call in a
// handler holds no value for them.
func (s *barnImportLayout) releaseExceptCodes(c *lowerer, codes []byte) {
	s.flush(c)
	if len(codes) == 3 && codes[0] == 2 && codes[1] == bytecode.ExceptCodesInLocal {
		delete(s.locals, int(codes[2]))
	}
	if len(codes) == 4 && codes[0] == 3 && codes[1] == bytecode.ExceptCodesInLocal {
		delete(s.locals, int(codes[2])<<8|int(codes[3]))
	}
}

// markRangeStart names the operand on top of the stack as loop's evaluated
// lower bound. Toast holds it as the loop's next value while it evaluates the
// upper bound (code_gen.cc STMT_RANGE; nativeVector.stmt names it the same).
func (s *barnImportLayout) markRangeStart(c *lowerer, loop *ir.RangeLoopStmt) {
	s.flush(c)
	if len(s.stack) != 0 {
		s.stack[len(s.stack)-1] = barnImportValue{origin: NativeValueOrigin{Kind: NativeRangeNext, Node: loop}}
	}
}

// leadingSplice reports whether node is a list, or a call whose argument
// list, starts with @expr; or a catch expression or try statement with a
// codes list that does, whose OP_SPLICE prepareExceptCodes emits under that
// owner, where Toast builds the codes as an argument list (nativeVector.codes).
func leadingSplice(node ir.Node) bool {
	var elements []ir.Expr
	switch n := node.(type) {
	case *ir.ListExpr:
		elements = n.Elements
	case *ir.BuiltinCallExpr:
		elements = n.Args
	case *ir.VerbCallExpr:
		elements = n.Args
	case *ir.CatchExpr:
		elements = n.Codes
	case *ir.TryStmt:
		for _, handler := range n.Handlers {
			if leadingSplice(&ir.ListExpr{Elements: handler.Codes}) {
				return true
			}
		}
		return false
	}
	if len(elements) == 0 {
		return false
	}
	_, splice := elements[0].(*ir.SpliceExpr)
	return splice
}

// keyedPropertyOperand returns the property expression whose value
// OP_GET_PROP_KEYED fetches under node, as compileKeyedPropertyIndex and
// compileKeyedMaphaskey emit it.
func keyedPropertyOperand(node ir.Node) (*ir.PropertyExpr, bool) {
	switch n := node.(type) {
	case *ir.IndexExpr:
		prop, ok := n.Expr.(*ir.PropertyExpr)
		return prop, ok
	case *ir.BuiltinCallExpr:
		return keyedMaphaskeyProperty(n)
	}
	return nil, false
}

// importSlotGap is how far the slot numbers the import layout records for
// compiler temporaries sit above the compacted slots of the compiled program.
func (c *lowerer) importSlotGap(compiled *bytecode.Program) int {
	return c.slotCount() - len(c.internalVariables) - len(compiled.VarNames)
}

func (s *barnImportLayout) currentNode() ir.Node {
	if len(s.nodes) == 0 {
		return nil
	}
	return s.nodes[len(s.nodes)-1].node
}

func (s *barnImportLayout) emit(c *lowerer, ip int) {
	s.flush(c)
	s.pending, s.pendingNode = ip, s.currentNode()
}

func (s *barnImportLayout) enter(c *lowerer, node ir.Node) func() {
	s.flush(c)
	entry := append([]barnImportValue(nil), s.stack...)
	entryHandlers := append([]barnImportHandler(nil), s.handlers...)
	if _, fork := node.(*ir.ForkStmt); fork {
		// The fork instruction consumes the delay it is given, so its body
		// starts at the statement's entry depth.
		s.forkDepths = append(s.forkDepths, len(entry))
	}
	s.nodes = append(s.nodes, barnImportNode{node: node, stack: entry, handlers: entryHandlers})
	return func() {
		s.flush(c)
		if _, expression := node.(ir.Expr); expression {
			s.stack = append(entry, barnImportValue{origin: NativeValueOrigin{Kind: NativeExpression, Node: node}})
		} else {
			s.stack = entry
			if statement, ok := node.(ir.Stmt); ok && isLoopStmt(statement) {
				s.stack = append(s.stack, barnImportValue{literal: types.NewInt(0), isLiteral: true})
			}
		}
		switch node.(type) {
		case *ir.VerbCallExpr, *ir.BuiltinCallExpr, *ir.IndexExpr:
			// The node's own argument, name and context helpers have already
			// been consumed.
			s.record(c, nativeSiteKey{node: node}, s.enclosingLocals(node))
		}
		s.nodes = s.nodes[:len(s.nodes)-1]
		s.handlers = entryHandlers
	}
}

// enclosingLocals are the temporaries of the constructs around node, which
// remain live across a call node makes.
func (s *barnImportLayout) enclosingLocals(node ir.Node) map[int]barnImportValue {
	locals := make(map[int]barnImportValue)
	for slot, value := range s.locals {
		if s.localOwners[slot] == node {
			continue
		}
		for _, active := range s.nodes {
			if s.localOwners[slot] == active.node {
				locals[slot] = value
				break
			}
		}
	}
	return locals
}

// record describes the call that the instruction just emitted makes.
func (s *barnImportLayout) record(c *lowerer, site nativeSiteKey, locals map[int]barnImportValue) {
	s.calls[site] = barnImportCall{IP: len(c.program.Code), Stack: append([]barnImportValue(nil), s.stack...), Locals: locals, Handlers: append([]barnImportHandler(nil), s.handlers...)}
}

// recordTarget describes the OP_PUSH_REF or, with store, the OP_INDEX_SET just
// emitted for target, which calls a WAIF's :_index or :_set_index. live are the
// assignment's own temporaries that it reads again after the call.
func (s *barnImportLayout) recordTarget(c *lowerer, target *ir.IndexTarget, store bool, live map[int]barnImportValue) {
	s.flush(c)
	locals := s.enclosingLocals(s.currentNode())
	for slot, value := range live {
		locals[slot] = value
	}
	if store {
		// The result goes to a local. Every other call pushes its result, so a
		// call's Stack ends with the operand that stands for it.
		s.stack = append(s.stack, barnImportValue{origin: NativeValueOrigin{Kind: NativeExpression, Node: target}})
		defer func() { s.stack = s.stack[:len(s.stack)-1] }()
	}
	s.record(c, nativeSiteKey{node: target, store: store}, locals)
}

// resetBranch starts a separately compiled arm with its enclosing expression's
// incoming operand stack rather than the previously emitted arm's result.
func (s *barnImportLayout) resetBranch(c *lowerer) {
	s.flush(c)
	if len(s.nodes) != 0 {
		s.stack = append([]barnImportValue(nil), s.nodes[len(s.nodes)-1].stack...)
	}
}

func (s *barnImportLayout) flush(c *lowerer) {
	if s.pending < 0 || s.err != nil {
		return
	}
	ip, node := s.pending, s.pendingNode
	s.pending = -1
	op, operands := bytecode.OpCode(c.program.Code[ip]), c.program.Code[ip+1:]
	wide := op == bytecode.OP_WIDE_LOCALS
	if wide {
		op, operands = bytecode.OpCode(operands[0]), operands[1:]
	}
	// slot is the instruction's first local operand.
	slot := func() int {
		if wide {
			return int(binary.BigEndian.Uint16(operands))
		}
		return int(operands[0])
	}
	pops, pushes, err := bytecode.InstructionStackEffect(op, operands)
	if err != nil {
		s.err = err
		return
	}
	if pops > len(s.stack) {
		s.err = fmt.Errorf("native import symbolic stack underflow at Barn IP %d (%s)", ip, op)
		return
	}
	consumed := append([]barnImportValue(nil), s.stack[len(s.stack)-pops:]...)
	s.stack = s.stack[:len(s.stack)-pops]
	value := barnImportValue{origin: NativeValueOrigin{Kind: NativeExpression, Node: node}}
	switch {
	case bytecode.IsImmediateInt(op):
		value = barnImportValue{literal: types.NewInt(int64(bytecode.GetImmediateValue(op))), isLiteral: true}
	case op == bytecode.OP_PUSH:
		value = barnImportValue{literal: c.program.Constants[operands[0]], isLiteral: true}
	case op == bytecode.OP_PUSH_WIDE:
		value = barnImportValue{literal: c.program.Constants[binary.BigEndian.Uint16(operands)], isLiteral: true}
	case op == bytecode.OP_PUSH_INT:
		value = barnImportValue{literal: types.NewInt(int64(binary.BigEndian.Uint64(operands))), isLiteral: true}
	case op == bytecode.OP_GET_VAR:
		if saved, ok := s.locals[slot()]; ok {
			value = saved
		}
	case op == bytecode.OP_SET_VAR || op == bytecode.OP_SET_LOCAL:
		s.locals[slot()] = consumed[0]
	case op == bytecode.OP_DUP:
		value = consumed[0]
	case op == bytecode.OP_GET_PROP_KEYED:
		// obj.prop of obj.prop[key] or maphaskey(obj.prop, key) leaves
		// [obj, value] where Toast's OP_GET_PROP leaves the value alone. The
		// value is the property expression's. Toast holds no object, so an
		// imported frame gets a non-object there: OP_INDEX_KEYED and
		// OP_MAPHASKEY_KEYED use it only to narrow the store's read of a
		// value read before the checkpoint, and skip that for a non-object.
		prop, ok := keyedPropertyOperand(node)
		if !ok {
			s.err = fmt.Errorf("native import: %s at Barn IP %d under %T", op, ip, node)
			return
		}
		s.stack = append(s.stack,
			barnImportValue{literal: types.NewInt(0), isLiteral: true},
			barnImportValue{origin: NativeValueOrigin{Kind: NativeExpression, Node: prop}})
		return
	case op == bytecode.OP_CHECK_ARGS:
		// The arguments it checks stay where they are.
		s.stack = append(s.stack, consumed...)
		return
	case op == bytecode.OP_MAKE_LIST && operands[0] == 0:
		// A spliced argument list starts empty before its first argument,
		// where Toast holds no list yet; the value is always {}.
		value = barnImportValue{literal: types.NewList(nil), isLiteral: true}
	case op == bytecode.OP_MAKE_LIST:
		value.origin = NativeValueOrigin{Kind: NativeListPrefix, Node: node, Aux: int(operands[0])}
	case op == bytecode.OP_SPLICE && leadingSplice(node):
		// A list built from a leading @expr starts from that list, as
		// Toast's first argument prefix does.
		value.origin = NativeValueOrigin{Kind: NativeListPrefix, Node: node, Aux: 1}
	case op == bytecode.OP_LIST_APPEND || op == bytecode.OP_LIST_EXTEND:
		prefix := node
		if consumed[0].origin.Kind == NativeListPrefix {
			prefix = consumed[0].origin.Node
		}
		value.origin = NativeValueOrigin{Kind: NativeListPrefix, Node: prefix, Aux: consumed[0].origin.Aux + 1}
	case op == bytecode.OP_MAKE_MAP:
		value.origin = NativeValueOrigin{Kind: NativeMapPrefix, Node: node}
	case op == bytecode.OP_INDEX_SET:
		target := slot()
		prior := s.locals[target]
		if prior.origin.Kind == NativeMapPrefix {
			prior.origin.Aux++
			s.locals[target] = prior
		}
	case op == bytecode.OP_ITER_PREP_COLUMNS || (op == bytecode.OP_ITER_PREP && operands[0] == bytecode.IterPrepLazy):
		container := barnImportValue{origin: NativeValueOrigin{Kind: NativeLoopContainer, Node: node}, projection: importValues}
		keys := container
		keys.projection = importKeys
		if op == bytecode.OP_ITER_PREP {
			length := container
			length.projection = importLength
			s.stack = append(s.stack, length)
		}
		s.stack = append(s.stack, container, keys)
		return
	case op == bytecode.OP_LENGTH:
		value = consumed[0]
		value.projection = importLength
	case op == bytecode.OP_TRY_EXCEPT || op == bytecode.OP_TRY_EXCEPT_WIDE || op == bytecode.OP_TRY_EXCEPT_LOCAL_WIDE || op == bytecode.OP_TRY_FINALLY || op == bytecode.OP_TRY_FINALLY_WIDE:
		s.handlers = append(s.handlers, barnImportHandler{Node: node, SetupIP: ip, StackDepth: len(s.stack)})
		if op == bytecode.OP_TRY_FINALLY_WIDE {
			s.finallys[node] = ip
		}
	case op == bytecode.OP_UNWIND_JUMP:
		s.exits[node] = ip
	case op == bytecode.OP_END_EXCEPT:
		if len(s.handlers) != 0 && s.handlers[len(s.handlers)-1].Node == node {
			s.handlers = s.handlers[:len(s.handlers)-1]
		}
	case op == bytecode.OP_END_FINALLY || op == bytecode.OP_END_FINALLY_WIDE:
		if len(s.handlers) != 0 && s.handlers[len(s.handlers)-1].Node == node {
			s.handlers = s.handlers[:len(s.handlers)-1]
		}
	}
	for range pushes {
		s.stack = append(s.stack, value)
	}
}
