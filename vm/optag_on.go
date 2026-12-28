//go:build opprofile

package vm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"runtime/pprof"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/types"
)

// Diagnostic build: every Go CPU profile sample taken inside executeLoop
// carries the label LabelOp, "<program>:<ip>", naming the MOO instruction that
// was running. WriteOpPrograms describes the programs. In OpCount mode the
// loop counts executions of each instruction instead of labelling them.
//
// Setting a goroutine's label is one pointer store. pprof.SetGoroutineLabels
// would also search a context on every instruction, and has no way to read the
// label it replaces, so the runtime functions behind it are used directly.
const opTagging = true

// LabelOp is the CPU sample label naming a MOO instruction.
const LabelOp = "moo.op"

const (
	OpOff int32 = iota
	OpLabel
	OpCount
)

// OpMode selects what executeLoop records. A loop reads it when it starts.
var OpMode atomic.Int32

//go:linkname setProfLabel runtime/pprof.runtime_setProfLabel
func setProfLabel(unsafe.Pointer)

//go:linkname getProfLabel runtime/pprof.runtime_getProfLabel
func getProfLabel() unsafe.Pointer

type opProgram struct {
	id     int64
	loc    types.ObjID
	verb   string
	prog   *bytecode.Program
	labels []unsafe.Pointer
	counts []atomic.Int64
}

var (
	opPrograms sync.Map // *bytecode.Program -> *opProgram
	opNextID   atomic.Int64
)

type opTagger struct {
	mode  int32
	saved unsafe.Pointer
	prog  *bytecode.Program
	entry *opProgram
}

func (t *opTagger) begin() {
	if t.mode = OpMode.Load(); t.mode == OpLabel {
		t.saved = getProfLabel()
	}
}

func (t *opTagger) end() {
	if t.mode == OpLabel {
		setProfLabel(t.saved)
	}
}

// set is not inlined so that its cost has its own name in the profile.
//
//go:noinline
func (t *opTagger) set(frame *StackFrame, ip int) {
	if t.mode == OpOff {
		return
	}
	if t.prog != frame.Program {
		t.prog, t.entry = frame.Program, opEntry(frame)
	}
	if t.mode == OpCount {
		t.entry.counts[ip].Add(1)
		return
	}
	label := atomic.LoadPointer(&t.entry.labels[ip])
	if label == nil {
		label = t.entry.label(ip)
	}
	setProfLabel(label)
}

func opEntry(frame *StackFrame) *opProgram {
	if e, ok := opPrograms.Load(frame.Program); ok {
		return e.(*opProgram)
	}
	n := len(frame.Program.Code)
	e, _ := opPrograms.LoadOrStore(frame.Program, &opProgram{
		id: opNextID.Add(1), loc: frame.VerbLoc, verb: frame.Verb, prog: frame.Program,
		labels: make([]unsafe.Pointer, n), counts: make([]atomic.Int64, n),
	})
	return e.(*opProgram)
}

func (e *opProgram) label(ip int) unsafe.Pointer {
	prior := getProfLabel()
	pprof.SetGoroutineLabels(pprof.WithLabels(context.Background(),
		pprof.Labels(LabelOp, strconv.FormatInt(e.id, 10)+":"+strconv.Itoa(ip))))
	label := getProfLabel()
	setProfLabel(prior)
	atomic.StorePointer(&e.labels[ip], label)
	return label
}

// ResetOpCounts zeroes the execution counts.
func ResetOpCounts() {
	opPrograms.Range(func(_, v any) bool {
		e := v.(*opProgram)
		for i := range e.counts {
			e.counts[i].Store(0)
		}
		return true
	})
}

// OpInstruction is one instruction of an OpProgram.
type OpInstruction struct {
	IP    int    `json:"ip"`
	Line  int    `json:"line"`
	Op    string `json:"op"`
	Arg   string `json:"arg,omitempty"` // builtin, property, verb or constant type
	Count int64  `json:"n,omitempty"`
}

// OpProgram describes one executed program.
type OpProgram struct {
	ID     int64           `json:"id"`
	Loc    int64           `json:"loc"`
	Verb   string          `json:"verb"`
	Source []string        `json:"source"`
	Code   []OpInstruction `json:"code"`
}

// WriteOpPrograms writes one OpProgram as JSON per line.
func WriteOpPrograms(w io.Writer, registry *builtins.Registry) error {
	out := json.NewEncoder(w)
	var err error
	opPrograms.Range(func(_, v any) bool {
		e := v.(*opProgram)
		p := OpProgram{ID: e.id, Loc: int64(e.loc), Verb: e.verb, Source: e.prog.Source}
		for _, row := range bytecode.Disassemble(e.prog) {
			at, rest, ok := strings.Cut(row, ": ")
			ip, bad := strconv.Atoi(strings.TrimSpace(at))
			if !ok || bad != nil {
				continue // heading
			}
			in := OpInstruction{IP: ip, Line: e.prog.LineForIP(ip), Count: e.counts[ip].Load()}
			op := bytecode.OpCode(e.prog.Code[ip])
			in.Op = op.String()
			if bytecode.IsImmediateInt(op) {
				in.Op = "IMM"
			}
			var operands []int
			for _, f := range strings.Fields(rest)[1:] {
				n, bad := strconv.Atoi(f)
				if bad != nil || len(f) != 3 {
					break
				}
				operands = append(operands, n)
			}
			in.Arg = opArg(e.prog, registry, op, operands)
			p.Code = append(p.Code, in)
		}
		err = out.Encode(p)
		return err == nil
	})
	return err
}

func opArg(p *bytecode.Program, registry *builtins.Registry, op bytecode.OpCode, operands []int) string {
	constant := func(i int) string {
		if i >= len(p.Constants) {
			return ""
		}
		if v := p.Constants[i]; v.Type() == types.TYPE_STR {
			return v.Str()
		}
		return ""
	}
	if len(operands) == 0 {
		return ""
	}
	switch op {
	case bytecode.OP_CALL_BUILTIN:
		return registry.NameByID(operands[0])
	case bytecode.OP_GET_PROP, bytecode.OP_GET_PROP_KEYED, bytecode.OP_SET_PROP, bytecode.OP_CALL_VERB:
		return constant(operands[0])
	case bytecode.OP_PUSH:
		if operands[0] < len(p.Constants) {
			return fmt.Sprintf("type%d", p.Constants[operands[0]].Type())
		}
	}
	return ""
}
