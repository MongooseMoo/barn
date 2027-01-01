package compiler

import (
	"fmt"
	"math"
	"slices"
	"sort"

	"github.com/MongooseMoo/barn/ir"
	"github.com/MongooseMoo/barn/types"
)

type nativeRefKind uint8

const (
	nativeLiteralRef nativeRefKind = iota
	nativeForkRef
	nativeVariableRef
	nativeLabelRef
	nativeStackRef
)

type nativeRef struct {
	at   int
	kind nativeRefKind
}

// nativeReduceOp is one op Toast's BYTECODE_REDUCE_REF pass reads
// (code_gen.cc stmt_to_code): a push or store of a variable in slot < 32,
// an ending op (OP_RETURN, OP_RETURN0, OP_DONE) or OP_CALL_VERB, at its raw
// byte position, and whether it lies inside a try body.
type nativeReduceOp struct {
	at   int
	kind nativeReduceKind
	slot int
	try  bool
}

type nativeReduceKind uint8

const (
	nativeReducePush nativeReduceKind = iota
	nativeReducePut
	nativeReduceEnd
	nativeReduceCallVerb
)

// nativeVRNames are the variables a verb call passes implicitly, which Toast
// never clears before one (code_gen.cc NON_VR_VAR_MASK).
var nativeVRNames = []string{"ARGSTR", "DOBJ", "DOBJSTR", "PREPSTR", "IOBJ", "IOBJSTR", "PLAYER"}

type nativeLoop struct {
	node                               ir.Node
	label, value, index                string
	top, bottom, topStack, bottomStack int
}
type nativeGenerator struct {
	names        *nativeNames
	literals     map[string]int
	literalBytes int
	forks        []NativeVectorLayout
	variableRefs int
}
type nativeVector struct {
	global                           *nativeGenerator
	rawSize                          int
	refs                             []nativeRef
	counts                           [5]int
	maxLiteral, maxFork, maxVariable int
	stack                            []NativeValueOrigin
	maxStack                         int
	labels                           []int
	labelOrigins                     map[int]NativeLabelOrigin
	controls                         []NativeControlOrigin
	loops                            []nativeLoop
	continuations                    []NativeContinuation
	exits                            []NativeExit // PC holds the label until finish
	savedStack                       int
	tryDepth                         int
	reduceOps                        []nativeReduceOp
	err                              error
}

// NativeLayout reconstructs the original compiler's layout without executing
// source or depending on an installed native server. Saved names are not slot
// order: Toast itself recompiles and reorders that environment on import.
func NativeLayout(program *ir.Program, savedNames []string, languageVersion int) (*NativeProgramLayout, error) {
	if err := ir.Validate(program); err != nil {
		return nil, err
	}
	names, err := makeNativeNames(program, languageVersion)
	if err != nil {
		return nil, err
	}
	_ = savedNames
	g := &nativeGenerator{names: names, literals: make(map[string]int)}
	main, err := g.vector(program.Statements, -1)
	if err != nil {
		return nil, err
	}
	return &NativeProgramLayout{VariableNames: append([]string(nil), names.names...), Vectors: append([]NativeVectorLayout{main}, g.forks...), LiteralBytes: g.literalBytes}, nil
}

func (g *nativeGenerator) vector(block []ir.Stmt, vector int) (NativeVectorLayout, error) {
	s := &nativeVector{global: g, savedStack: -1}
	s.block(block)
	s.reduceOp(nativeReduceEnd, 0)
	s.emit(1) // OP_DONE
	if s.err != nil {
		return NativeVectorLayout{}, s.err
	}
	if len(s.stack) != 0 {
		return NativeVectorLayout{}, fmt.Errorf("native vector leaves %d operands", len(s.stack))
	}
	layout := s.finish(vector)
	layout.Body = block
	return layout, nil
}

func (s *nativeVector) emit(bytes int) { s.rawSize += bytes }
func (s *nativeVector) ref(kind nativeRefKind) {
	s.refs = append(s.refs, nativeRef{s.rawSize, kind})
	s.counts[kind]++
	s.rawSize++
}
func (s *nativeVector) push(origin NativeValueOrigin) {
	s.stack = append(s.stack, origin)
	s.maxStack = max(s.maxStack, len(s.stack))
}
func (s *nativeVector) pop(count int) {
	if count > len(s.stack) {
		if s.err == nil {
			s.err = fmt.Errorf("native layout operand underflow: %d from %d", count, len(s.stack))
		}
		return
	}
	s.stack = s.stack[:len(s.stack)-count]
}
func (s *nativeVector) result(node ir.Node, count int) {
	s.pop(count)
	s.push(NativeValueOrigin{Kind: NativeExpression, Node: node})
}
func (s *nativeVector) label() int         { s.labels = append(s.labels, -1); return len(s.labels) - 1 }
func (s *nativeVector) bind(label int)     { s.labels[label] = s.rawSize }
func (s *nativeVector) labelRef(label int) { s.ref(nativeLabelRef) }

func (s *nativeVector) markLabel(label int, node ir.Node, kind NativeLabelKind, aux int) {
	if s.labelOrigins == nil {
		s.labelOrigins = make(map[int]NativeLabelOrigin)
	}
	s.labelOrigins[label] = NativeLabelOrigin{Node: node, Kind: kind, Aux: aux}
}
func (s *nativeVector) varRef(name string) {
	slot, ok := s.global.names.slots[canonicalIdentifier(name)]
	if !ok {
		if s.err == nil {
			s.err = fmt.Errorf("native variable %q not declared", name)
		}
		return
	}
	s.ref(nativeVariableRef)
	s.maxVariable = max(s.maxVariable, slot)
	s.global.variableRefs++
}
func (s *nativeVector) varOp(name string, kind nativeReduceKind) {
	slot, ok := s.global.names.slots[canonicalIdentifier(name)]
	if ok && slot < 32 {
		s.reduceOp(kind, slot)
	}
	s.emit(1)
	if slot >= 32 {
		s.varRef(name)
	}
}

// reduceOp records the op about to be emitted at the current raw position.
func (s *nativeVector) reduceOp(kind nativeReduceKind, slot int) {
	s.reduceOps = append(s.reduceOps, nativeReduceOp{at: s.rawSize, kind: kind, slot: slot, try: s.tryDepth > 0})
}

// annotateContinuationClears computes Toast's cleared-variable metadata with
// one backward and one forward pass over the relevant operations in each
// block. Refs, reduce ops and continuation PCs are in emission order.
func (s *nativeVector) annotateContinuationClears() {
	if len(s.continuations) == 0 {
		return
	}
	var smallBoundaries [16]int
	boundaries := smallBoundaries[:1]
	if capacity := s.counts[nativeLabelRef] + s.counts[nativeForkRef] + 2; capacity > cap(boundaries) {
		boundaries = make([]int, 1, capacity)
	}
	for _, r := range s.refs {
		if r.kind == nativeLabelRef || r.kind == nativeForkRef {
			boundaries = append(boundaries, r.at)
		}
	}
	boundaries = append(boundaries, s.rawSize)
	var smallLabels [16]int
	labels := append(smallLabels[:0], s.labels...)
	slices.Sort(labels)

	vr := ^uint32(0)
	for _, name := range nativeVRNames {
		if slot, ok := s.global.names.slots[name]; ok && slot < 32 {
			vr &^= 1 << slot
		}
	}
	var smallClears [32]bool
	blockClears := smallClears[:0]
	for i := 0; i < len(s.continuations); {
		// A continuation at a boundary belongs to the preceding block: its
		// call ended there. Reduce operations at the boundary belong to the
		// next block.
		block := sort.SearchInts(boundaries, s.continuations[i].PC)
		lo, hi := boundaries[block-1], boundaries[block]
		start := sort.Search(len(s.reduceOps), func(j int) bool { return s.reduceOps[j].at >= lo })
		end := sort.Search(len(s.reduceOps), func(j int) bool { return s.reduceOps[j].at >= hi })
		ops := s.reduceOps[start:end]
		if len(ops) > cap(blockClears) {
			blockClears = make([]bool, len(ops))
		} else {
			blockClears = blockClears[:len(ops)]
			clear(blockClears)
		}
		markNativeBlockClears(ops, blockClears, vr)

		var unbound uint32
		var latestClear [32]int
		lastLabel := lo
		nextLabel := sort.Search(len(labels), func(j int) bool { return labels[j] > lo })
		nextOp := 0
		for ; i < len(s.continuations) && s.continuations[i].PC <= hi; i++ {
			site := &s.continuations[i]
			for nextLabel < len(labels) && labels[nextLabel] < site.PC {
				lastLabel = labels[nextLabel]
				nextLabel++
			}
			for nextOp < len(ops) && ops[nextOp].at < site.PC {
				op := ops[nextOp]
				if blockClears[nextOp] {
					unbound |= 1 << op.slot
					latestClear[op.slot] = op.at
				} else if op.kind == nativeReducePut {
					unbound &^= 1 << op.slot
				} else if op.kind == nativeReduceEnd && !op.try {
					// A return outside a try body ends the activation
					// (execute.cc OP_RETURN unwinds only to a finally
					// marker), so nothing falls through it: what follows is
					// reached only by a jump, which carries no clear.
					unbound = 0
				}
				nextOp++
			}

			// A jump to an interior label can only skip a currently cleared
			// slot if its final clear occurred before that label. The latest
			// eligible label tests every earlier label at once.
			for slot := range latestClear {
				if unbound&(1<<slot) == 0 {
					continue
				}
				if latestClear[slot] < lastLabel {
					site.Cleared = nil
					site.ClearUnknown = true
					break
				}
				site.Cleared = append(site.Cleared, s.global.names.names[slot])
			}
		}
	}
}

// Toast's backward reference reduction (code_gen.cc stmt_to_code) clears
// the last push before a store or ending op. Try-body ops set no bits and
// verb calls preserve the implicit variables.
func markNativeBlockClears(ops []nativeReduceOp, clears []bool, vr uint32) {
	var bits uint32
	for i := len(ops) - 1; i >= 0; i-- {
		op := ops[i]
		switch {
		case op.kind == nativeReducePush:
			if bits&(1<<op.slot) != 0 {
				bits &^= 1 << op.slot
				clears[i] = true
			}
		case op.try:
		case op.kind == nativeReducePut:
			bits |= 1 << op.slot
		case op.kind == nativeReduceEnd:
			bits = ^uint32(0)
		case op.kind == nativeReduceCallVerb:
			bits &= vr
		}
	}
}

// literal refers to the literal named by key, whose value_bytes() is size.
func (s *nativeVector) literal(key string, size int) {
	index, exists := s.global.literals[key]
	if !exists {
		index = len(s.global.literals)
		s.global.literals[key] = index
		s.global.literalBytes += size
	}
	s.emit(1)
	s.ref(nativeLiteralRef)
	s.maxLiteral = max(s.maxLiteral, index)
}
func (s *nativeVector) stringLiteral(value string, node ir.Node, kind NativeValueKind) {
	s.literal("s:"+value, types.ValueBytes(types.NewStr(value)))
	s.push(NativeValueOrigin{Kind: kind, Node: node})
}
func (s *nativeVector) call(node ir.Node, consumed, bytes int) {
	s.emit(bytes)
	s.result(node, consumed)
	controls := make([]NativeControlOrigin, len(s.controls))
	for i, c := range s.controls {
		controls[i] = c
		controls[i].HandlerPCs = append([]int(nil), c.HandlerPCs...)
	}
	s.continuations = append(s.continuations, NativeContinuation{Node: node, PC: s.rawSize, Stack: append([]NativeValueOrigin(nil), s.stack...), Controls: controls})
}

// storeIndex emits the OP_INDEXSET of target in an assignment of assigned.
func (s *nativeVector) storeIndex(target *ir.IndexTarget, assigned ir.Expr) {
	s.call(target, 3, 1)
	s.continuations[len(s.continuations)-1].Assigned = assigned
}
func nativeRefWidth(value int) int {
	if value <= 256 {
		return 1
	}
	if value <= 65536 {
		return 2
	}
	return 4
}
func (s *nativeVector) finish(vector int) NativeVectorLayout {
	l := NativeVectorLayout{Vector: vector, MaxStack: s.maxStack, LiteralWidth: nativeRefWidth(max(s.maxLiteral, len(s.global.literals))), ForkWidth: nativeRefWidth(max(s.maxFork, len(s.global.forks))), VariableWidth: nativeRefWidth(max(s.maxVariable, s.global.variableRefs)), StackWidth: nativeRefWidth(s.maxStack)}
	base := s.rawSize + (l.LiteralWidth-1)*s.counts[nativeLiteralRef] + (l.ForkWidth-1)*s.counts[nativeForkRef] + (l.VariableWidth-1)*s.counts[nativeVariableRef]
	l.LabelWidth = 1
	if base > 256 {
		l.LabelWidth = 2
		if base+s.counts[nativeLabelRef] > 65536 {
			l.LabelWidth = 4
		}
	}
	l.Size = base + (l.LabelWidth-1)*s.counts[nativeLabelRef]
	widths := [5]int{l.LiteralWidth, l.ForkWidth, l.VariableWidth, l.LabelWidth, l.StackWidth}
	expand := func(raw int, stackRefs bool) int {
		pc := raw
		for _, r := range s.refs {
			if r.at >= raw {
				break
			}
			if r.kind != nativeStackRef || stackRefs {
				pc += widths[r.kind] - 1
			}
		}
		return pc
	}
	labelPC := func(label int) int {
		if label < 0 || label >= len(s.labels) || s.labels[label] < 0 {
			return -1
		}
		return expand(s.labels[label], false)
	}
	s.annotateContinuationClears()
	for _, site := range s.continuations {
		site.Vector = vector
		site.PC = expand(site.PC, true)
		for i := range site.Stack {
			if site.Stack[i].Kind == NativeHandlerLabel || site.Stack[i].Kind == NativeFinallyMarker {
				site.Stack[i].LabelPC = labelPC(site.Stack[i].LabelPC)
			}
		}
		for i := range site.Controls {
			for j, label := range site.Controls[i].HandlerPCs {
				site.Controls[i].HandlerPCs[j] = labelPC(label)
			}
		}
		l.Continuations = append(l.Continuations, site)
	}
	for _, exit := range s.exits {
		exit.PC = labelPC(exit.PC)
		l.Exits = append(l.Exits, exit)
	}
	for label := range s.labels {
		if origin, ok := s.labelOrigins[label]; ok {
			origin.PC = labelPC(label)
			l.Labels = append(l.Labels, origin)
		}
	}
	return l
}

func (s *nativeVector) number(e ir.Expr) bool {
	literal, ok := ir.NumericLiteral(e)
	if !ok {
		return false
	}
	if literal.Kind == ir.LiteralInt {
		integer := literal.IntValue
		if integer >= -10 && integer <= 97 {
			s.emit(1)
		} else {
			s.literal(fmt.Sprintf("i:%d", integer), types.ValueBytes(types.NewInt(integer)))
		}
	} else {
		floating := literal.FloatValue
		if floating == 0 {
			floating = 0
		}
		s.literal(fmt.Sprintf("f:%x", math.Float64bits(floating)), types.ValueBytes(types.NewFloat(floating)))
	}
	s.push(NativeValueOrigin{Kind: NativeExpression, Node: e})
	return true
}
