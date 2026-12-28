package bytecode

import (
	"sort"
	"sync"
	"sync/atomic"

	"github.com/MongooseMoo/barn/internal/slotop"
	"github.com/MongooseMoo/barn/types"
)

// MaxLocals is the number of local slots addressable by a one-byte variable
// operand. Named variables fill slots from the bottom and compiler temporaries
// from the top, so NumLocals may reach MaxLocals with only a few VarNames.
const MaxLocals = 256

// MaxWideLocals is the number of local slots an OP_WIDE_LOCALS program can
// name: one fewer than a uint16 holds, so the one-based variable operands of
// TRY_EXCEPT_LOCAL_WIDE and FORK_LOCAL_WIDE also fit.
const MaxWideLocals = 1<<16 - 1

// ProgramFlags are conservative compile-time hints, never authority to
// publish an unvalidated write. Zero means unknown.
type ProgramFlags uint8

const (
	ProgramNoDirectWrites ProgramFlags = 1 << iota
	ProgramLeafReadOnly
)

// Program represents compiled bytecode
type Program struct {
	Flags ProgramFlags
	// BuiltinLayout binds compiled IDs to their registry layout. Zero is reserved
	// for deliberately hand-assembled bytecode, not compiler output.
	BuiltinLayout [32]byte
	Code          []byte        // Bytecode instructions
	Constants     []types.Value // Constant pool
	VarNames      []string      // Variable name table
	LineInfo      []LineEntry   // Source line mapping in nondecreasing StartIP order
	NumLocals     int           // Number of local variables
	Source        []string      // Source lines (1-based by index+1), optional
	BuiltinSlots  BuiltinSlots  // One-based local slots for built-in variables (zero = unused)
	FrameBindings FrameBindings // Groups of locals needed on entry, zero for unclassified programs
	Origin        Origin        // Which compile of Source produced this program
	// HandlerLines gives, for each except arm, its first instruction and the
	// line of its `except`, where a caught error lands (line coverage). Sorted
	// by StartIP. The compiler fills it when it numbers lines Toast's way.
	HandlerLines []LineEntry
	// ContinueTargets lists the instructions a `continue` jumps to that carry
	// a line Toast runs only when the body falls through: a collection loop's
	// increment, on its `endfor` line. Toast's continue goes straight to the
	// loop header, so line coverage does not record the target for that
	// arrival. The compiler fills it when it numbers lines Toast's way.
	ContinueTargets []int
	// PropertyAssignmentResults lists setters whose saved operand is the result
	// of a plain property assignment. Collection writebacks discard the setter
	// result and retain the original RHS. This metadata is rebuilt from source.
	PropertyAssignmentResults []int
	// PropertyUses is optional. Fork extracts and persisted bytecode without
	// proof of a private use take ordinary whole-property dependencies.
	PropertyUses map[int]*slotop.Plan
	// EntryLookup says that a call with two arguments, the first of them not
	// a list, returns this[args[1]] or args[2] and does nothing else.
	EntryLookup bool
	// BuiltinPropertyConstants[i] holds a one-based built-in property ID
	// or zero for any other constant, so a property read
	// with a static name need not classify it again. The compiler fills it;
	// it is nil on a program from anywhere else, whose reads classify the name
	// when they run.
	BuiltinPropertyConstants []uint8
	// WaifPropertyKeys holds prefixed, ASCII-folded spellings only for
	// property operands. Preserve the original spelling for native errors.
	WaifPropertyKeys map[int]string

	// CallSites is runtime scratch with one slot per verb call instruction.
	// Programs built without the compiler have none and take the uncached
	// path. It is not part of what the program means.
	CallSites *CallSites

	// ForkBodies is runtime scratch holding the fork bodies already extracted
	// from this program, so each body is extracted once, not on every fork. The
	// compiler makes it, and extraction gives every body it caches its own; a
	// program built anywhere else has none and extracts on every fork. It is
	// not part of what the program means.
	ForkBodies *ForkBodies

	// Cleared is runtime scratch holding, for each call already asked about, the
	// variables Toast holds unbound while an activation waits there. The
	// compiler makes it, and each fork body it extracts has its own; a program
	// built anywhere else has none and is resolved on every question. It is not
	// part of what the program means.
	Cleared *ClearedNames

	// ForkSources holds, for each fork instruction in code order, its body
	// as Toast unparses a fork vector: fully parenthesized, not indented. It
	// is the code a checkpoint saves for a task queued by that fork. The
	// compiler makes it from the parsed source, and a fork body extracted
	// from the program shares it; a program built anywhere else has none.
	ForkSources [][]string
}

// ForkBodies maps a fork body's range in its parent program to the extracted
// sub-program. Programs are shared by every task running them, so the map is
// safe for concurrent use; a cached sub-program is shared the same way.
type ForkBodies struct {
	bodies sync.Map // forkBodyRange -> *Program
}

type forkBodyRange struct{ ip, length int }

// ClearedNames maps the instruction position after a call to the variables
// cleared there. Programs are shared by every task running them, so the map is
// safe for concurrent use and its names are never changed.
type ClearedNames struct {
	names sync.Map // int -> []string
}

// ClearedAt is the variables cleared at the call ending at ip. It asks resolve
// once for each position: the answer depends on the program alone, and finding
// it compiles the program's source again.
func (p *Program) ClearedAt(ip int, resolve func() []string) []string {
	if p.Cleared == nil {
		return resolve()
	}
	if names, ok := p.Cleared.names.Load(ip); ok {
		return names.([]string)
	}
	names, _ := p.Cleared.names.LoadOrStore(ip, resolve())
	return names.([]string)
}

// CallSites indexes verb calls and pass by the PC of the final
// argument-count byte, independent of opcode width. Fork bodies retain
// their parent's slots with an offset for rebased instructions.
type CallSites struct {
	pcs    []int
	slots  []atomic.Value
	offset int
}

// NewCallSites takes ownership of the compiler's increasing list of PCs.
func NewCallSites(pcs []int) *CallSites {
	if len(pcs) == 0 {
		return nil
	}
	return &CallSites{pcs: pcs, slots: make([]atomic.Value, len(pcs))}
}

// Slot is nil for a program or instruction with no compiled site.
func (c *CallSites) Slot(pc int) *atomic.Value {
	if c == nil {
		return nil
	}
	pc += c.offset
	index := sort.SearchInts(c.pcs, pc)
	if index == len(c.pcs) || c.pcs[index] != pc {
		return nil
	}
	return &c.slots[index]
}

func (c *CallSites) fork(offset int) *CallSites {
	if c == nil {
		return nil
	}
	return &CallSites{pcs: c.pcs, slots: c.slots, offset: c.offset + offset}
}

// IsBuiltinPropertyName reports whether name, in any case, is one of the
// server-maintained object properties: name, owner, location, contents,
// last_move, programmer, wizard, r, w, f, a. add_property rejects them, and a
// lookup by name finds the built-in property even when a loaded database
// defines a property with that name. parent/parents/children/player are
// NOT properties -- they have dedicated accessor built-in functions (parent(),
// parents(), children(), is_player()), so `.parent` etc. raise E_PROPNF.
func IsBuiltinPropertyName(name string) bool {
	_, ok := BuiltinPropertyKey(name)
	return ok
}

// BuiltinPropertyKey returns the lower-case built-in property name that name
// spells, and whether it spells one. Toast compares with strcasecmp
// (src/db_properties.cc db_find_property), which folds ASCII letters only, so
// a name holding any other character is never a built-in property name.
func BuiltinPropertyKey(name string) (string, bool) {
	if id := builtinPropertyID(name); id != 0 {
		return builtinPropertyKeys[id-1], true
	}
	return "", false
}

func builtinPropertyID(name string) uint8 {
	for i, key := range builtinPropertyKeys {
		if len(key) == len(name) && asciiFoldEqual(key, name) {
			return uint8(i + 1)
		}
	}
	return 0
}

var builtinPropertyKeys = [...]string{
	"name", "owner", "location", "contents", "last_move",
	"programmer", "wizard", "r", "w", "f", "a",
}

// asciiFoldEqual reports whether s, with ASCII letters lowered, equals lower,
// which is lower case and as long as s.
func asciiFoldEqual(lower, s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lower[i] {
			return false
		}
	}
	return true
}

// ClassifyEffects classifies finished compiler output in one pass. Unknown
// builtin IDs, implementation-owned effects and non-pure descriptors cannot
// prove a read-only leaf. Calls into MOO may write indirectly.
func (p *Program) ClassifyEffects(pure []bool) {
	flags := ProgramNoDirectWrites | ProgramLeafReadOnly
	p.Flags = 0
	for ip := 0; ip < len(p.Code); {
		op := OpCode(p.Code[ip])
		rest := p.Code[ip+1:]
		n := instructionOperandCount(op, rest)
		if n < 0 || n > len(rest) {
			return
		}
		switch op {
		case OP_SET_PROP, OP_SET_PROP_WIDE, OP_SET_PROP_DYNAMIC, OP_SET_PROP_KEYED,
			OP_FORK, OP_FORK_WIDE, OP_FORK_LOCAL_WIDE:
			return
		case OP_CALL_VERB, OP_CALL_VERB_WIDE, OP_CALL_VERB_DYNAMIC, OP_PASS:
			flags &^= ProgramLeafReadOnly
		case OP_CALL_BUILTIN, OP_CALL_BUILTIN_WIDE:
			id := int(rest[0])
			if op == OP_CALL_BUILTIN_WIDE {
				id = id<<8 | int(rest[1])
			}
			if id >= len(pure) || !pure[id] {
				return
			}
		}
		ip += 1 + n
	}
	p.Flags = flags
}

// ClassifyPropertyConstants fills BuiltinPropertyConstants from Constants.
func (p *Program) ClassifyPropertyConstants() {
	p.BuiltinPropertyConstants = make([]uint8, len(p.Constants))
	for i, constant := range p.Constants {
		if constant.Type() == types.TYPE_STR {
			p.BuiltinPropertyConstants[i] = builtinPropertyID(constant.Str())
		}
	}
}

// BuiltinPropertyConstantKey returns the canonical name or the empty string.
func (p *Program) BuiltinPropertyConstantKey(index int) string {
	if index < len(p.BuiltinPropertyConstants) {
		if id := p.BuiltinPropertyConstants[index]; id != 0 {
			return builtinPropertyKeys[id-1]
		}
		return ""
	}
	key, _ := BuiltinPropertyKey(p.Constants[index].Str())
	return key
}

// IsBuiltinPropertyConstant reports whether the string constant at index names
// a built-in property, from BuiltinPropertyConstants when the compiler filled
// it.
func (p *Program) IsBuiltinPropertyConstant(index int) bool {
	if index < len(p.BuiltinPropertyConstants) {
		return p.BuiltinPropertyConstants[index] != 0
	}
	return IsBuiltinPropertyName(p.Constants[index].Str())
}

// FrameBindings groups work on the verb-entry path. Hand-built and restored
// bytecode may have only BuiltinSlots, so reserve zero for the generic path.
type FrameBindings uint8

const (
	frameClassified FrameBindings = 1 << iota
	BindReceiver
	BindCallLocals
	BindCommands
	BindTypes
	// DirectArgs means every use of `args` is an element read args[constant]
	// or a statement `{...} = args;` with no default expression. The
	// interpreter runs both on a call's raw arguments, without the list.
	DirectArgs
)

// ClassifyFrameBindings runs once after local layout is final.
func (p *Program) ClassifyFrameBindings() {
	s := &p.BuiltinSlots
	p.FrameBindings = frameClassified
	if s.This != 0 {
		p.FrameBindings |= BindReceiver
	}
	if s.Caller|s.Player|s.Verb|s.Args != 0 {
		p.FrameBindings |= BindCallLocals
	}
	if s.HasCommandSlots() {
		p.FrameBindings |= BindCommands
	}
	if len(s.TypeConstants) != 0 {
		p.FrameBindings |= BindTypes
	}
	if s.Args != 0 && p.directArgs(s.Args-1) {
		p.FrameBindings |= DirectArgs
	}
}

// directArgs reports whether every instruction naming slot starts one of the
// two forms the interpreter runs on raw arguments (DirectArgs).
func (p *Program) directArgs(slot int) bool {
	_, instructions, err := decodeInstructions(p.Code)
	if err != nil {
		return false
	}
	for _, instruction := range instructions {
		named := false
		instruction.remapLocals(func(local int) int {
			named = named || local == slot
			return local
		})
		if named && (instruction.op != OP_GET_VAR || instruction.wide || !directRead(p.Code[instruction.next:])) {
			return false
		}
	}
	return true
}

func directRead(c []byte) bool {
	if len(c) < 2 {
		return false
	}
	if IsImmediateInt(OpCode(c[0])) {
		return OpCode(c[1]) == OP_INDEX
	}
	if OpCode(c[0]) != OP_DUP || OpCode(c[1]) != OP_SCATTER {
		return false
	}
	end := 2 + instructionOperandCount(OP_SCATTER, c[2:])
	return end < len(c) && OpCode(c[end]) == OP_POP
}

func (s *BuiltinSlots) HasCommandSlots() bool {
	return s.Argstr|s.Dobjstr|s.Iobjstr|s.Prepstr|s.Dobj|s.Iobj != 0
}

// BuiltinSlots caches the local-variable slots populated when a verb frame is
// created. Slots are stored one-based so the zero value means "not referenced".
type BuiltinSlots struct {
	This, Player, Caller, Verb, Args              int
	Argstr, Dobjstr, Iobjstr, Prepstr, Dobj, Iobj int
	TypeConstants                                 []TypeConstantSlot
}

// TypeConstantSlot records the initial value of a mutable built-in variable
// that Toast binds in every frame (eval_env.cc fill_in_rt_consts): the type
// constants, and true and false.
type TypeConstantSlot struct {
	Slot  int
	Value types.Value
}

// Set records the slot for a built-in variable. It returns false for ordinary
// local variables.
func (s *BuiltinSlots) Set(name string, slot int) bool {
	encoded := slot + 1
	var target *int
	switch name {
	case "this":
		target = &s.This
	case "player":
		target = &s.Player
	case "caller":
		target = &s.Caller
	case "verb":
		target = &s.Verb
	case "args":
		target = &s.Args
	case "argstr":
		target = &s.Argstr
	case "dobjstr":
		target = &s.Dobjstr
	case "iobjstr":
		target = &s.Iobjstr
	case "prepstr":
		target = &s.Prepstr
	case "dobj":
		target = &s.Dobj
	case "iobj":
		target = &s.Iobj
	case "int", "num", "obj", "str", "err", "list", "float", "map", "anon", "waif", "bool":
		initial := map[string]types.TypeCode{
			"int": types.TYPE_INT, "num": types.TYPE_INT, "obj": types.TYPE_OBJ,
			"str": types.TYPE_STR, "err": types.TYPE_ERR, "list": types.TYPE_LIST,
			"float": types.TYPE_FLOAT, "map": types.TYPE_MAP, "anon": types.TYPE_ANON,
			"waif": types.TYPE_WAIF, "bool": types.TYPE_BOOL,
		}
		s.TypeConstants = append(s.TypeConstants, TypeConstantSlot{Slot: encoded, Value: types.NewInt(int64(initial[name]))})
		return true
	case "true", "false":
		s.TypeConstants = append(s.TypeConstants, TypeConstantSlot{Slot: encoded, Value: types.NewBool(name == "true")})
		return true
	default:
		return false
	}
	*target = encoded
	return true
}

// LineEntry maps bytecode IP to source line
type LineEntry struct {
	StartIP int // First IP for this line
	Line    int // Source line number
	// Hot marks a line Toast gives the code a compound statement adds around
	// its bodies (a loop's back jump and exit, the end of an if arm or try
	// body, finally and endtry). Lookups use it; Fingerprint leaves it out, so
	// a program keeps the fingerprint it had before these lines were added
	// and a task suspended in it still restores.
	Hot bool
}

// LineForIP returns the source line number for a given IP.
func (p *Program) LineForIP(ip int) int {
	lines := p.LineInfo
	if len(lines) == 0 {
		return 0
	}
	last := len(lines) - 1
	if lines[last].StartIP <= ip {
		return lines[last].Line
	}
	i := sort.Search(last, func(i int) bool { return lines[i].StartIP > ip })
	if i == 0 {
		return 0
	}
	return lines[i-1].Line
}

// IsContinueTarget reports whether ip is in ContinueTargets.
func (p *Program) IsContinueTarget(ip int) bool {
	for _, target := range p.ContinueTargets {
		if target == ip {
			return true
		}
	}
	return false
}

// HandlerLine returns the `except` line of the arm whose first instruction is
// at ip, or 0 when no arm starts there.
func (p *Program) HandlerLine(ip int) int {
	for _, entry := range p.HandlerLines {
		if entry.StartIP == ip {
			return entry.Line
		}
	}
	return 0
}

// WithFirstLine returns p numbered from source line first instead of 1: each
// line entry moves by first-1, as Toast's find_line_number counts from a
// program's first_lineno (decompile.cc). A queued forked task's saved code is
// its fork body alone, and the checkpoint header holds the line the body began
// on in its verb (tasks.cc read_task_queue sets first_lineno from it), so a
// restored fork reports its verb's line numbers. A first line below 2 leaves p
// numbered from 1. Origin.FirstLine records the shift, so the program can be
// rebuilt. p is not changed; programs are shared through the compiler's cache.
func (p *Program) WithFirstLine(first int) *Program {
	if p == nil || first <= 1 {
		return p
	}
	shifted := *p
	shifted.Origin.FirstLine = first
	shifted.LineInfo = make([]LineEntry, len(p.LineInfo))
	for i, entry := range p.LineInfo {
		shifted.LineInfo[i] = LineEntry{StartIP: entry.StartIP, Line: entry.Line + first - 1, Hot: entry.Hot}
	}
	shifted.HandlerLines = make([]LineEntry, len(p.HandlerLines))
	for i, entry := range p.HandlerLines {
		shifted.HandlerLines[i] = LineEntry{StartIP: entry.StartIP, Line: entry.Line + first - 1}
	}
	if p.ForkBodies != nil {
		// Bodies cached on p carry p's line numbers.
		shifted.ForkBodies = &ForkBodies{}
	}
	return &shifted
}

// LoopType represents the type of loop
type LoopType int

const (
	LoopRange LoopType = iota
	LoopList
	LoopMap
)

// LoopState tracks the state of a loop during execution
type LoopState struct {
	Type     LoopType    // Range, List, or Map
	StartIP  int         // Loop body start
	EndIP    int         // After loop
	Label    string      // Optional name
	Iterator interface{} // Current position
	End      interface{} // End value/index
}

// HandlerType represents the type of exception handler
type HandlerType int

const (
	HandlerExcept HandlerType = iota
	HandlerFinally
)

// Handler represents an exception handler
type Handler struct {
	Type       HandlerType // Except or Finally
	HandlerIP  int         // Handler code location
	EndIP      int         // End of handler block
	Codes      []byte      // Errors to catch (except), as OP_TRY_EXCEPT code bytes; empty is ANY; see CodesLocal
	VarIndex   int         // Variable for error (except, -1 if none)
	StackDepth int         // Operand stack depth to restore on unwind
	ExceptBase int         // One-based first sibling handler; zero for older snapshots
}

// FinallyContains reports whether target is inside a particular cleanup body.
// Its matching END_FINALLY carries the same absolute handler identity.
func (program *Program) FinallyContains(finallyIP, target int) bool {
	if finallyIP <= 0 || target < finallyIP || target >= len(program.Code) {
		return false
	}
	for ip := finallyIP; ip < len(program.Code); {
		op := OpCode(program.Code[ip])
		start := ip
		ip++
		count := instructionOperandCount(op, program.Code[ip:])
		if count > len(program.Code)-ip {
			return false
		}
		if (op == OP_END_FINALLY_WIDE && count == 4 && int(decodeAbsoluteWide(program.Code[ip:ip+4])) == finallyIP) ||
			(op == OP_END_FINALLY && count == 2 && decodeAbsoluteShort(program.Code[ip], program.Code[ip+1]) == finallyIP) {
			return target <= start
		}
		ip += count
	}
	return false
}

// FinallyOwnersAt returns cleanup identities whose bodies contain target.
func (program *Program) FinallyOwnersAt(target int) []int {
	var owners []int
	for ip := 0; ip < len(program.Code); {
		op := OpCode(program.Code[ip])
		ip++
		count := instructionOperandCount(op, program.Code[ip:])
		if count > len(program.Code)-ip {
			return nil
		}
		owner := 0
		if op == OP_END_FINALLY_WIDE && count == 4 {
			owner = int(decodeAbsoluteWide(program.Code[ip : ip+4]))
		}
		if op == OP_END_FINALLY && count == 2 {
			owner = decodeAbsoluteShort(program.Code[ip], program.Code[ip+1])
		}
		if program.FinallyContains(owner, target) {
			found := false
			for _, existing := range owners {
				if existing == owner {
					found = true
				}
			}
			if !found {
				owners = append(owners, owner)
			}
		}
		ip += count
	}
	return owners
}

// ExceptCodesInLocal marks an except clause whose codes are not all error
// literals. Its code bytes in OP_TRY_EXCEPT (and so its Handler.Codes) are
// exactly {ExceptCodesInLocal, slot}, or {ExceptCodesInLocal, slot>>8,
// slot&0xFF} for a slot above 255 (OP_WIDE_LOCALS programs): the arm's code list was evaluated into
// local slot before the try was entered, as Toast evaluates every arm's codes
// then (code_gen.cc generate_codes). No error code has this value.
const ExceptCodesInLocal = 0xFF

// clauseCodesInLocal reports whether an OP_TRY_EXCEPT clause, starting at its
// code count, is an ExceptCodesInLocal clause.
func clauseCodesInLocal(clause []byte) bool {
	return len(clause) >= 3 && clause[1] == ExceptCodesInLocal &&
		(clause[0] == 2 || (clause[0] == 3 && len(clause) >= 4))
}

// clauseCodesLocal is the slot of an ExceptCodesInLocal clause, starting at
// its code count.
func clauseCodesLocal(clause []byte) int {
	if clause[0] == 3 {
		return int(clause[2])<<8 | int(clause[3])
	}
	return int(clause[2])
}

// CodesLocal reports the local slot holding the evaluated code list of a
// clause whose codes are expressions.
func (h *Handler) CodesLocal() (slot int, ok bool) {
	if len(h.Codes) == 2 && h.Codes[0] == ExceptCodesInLocal {
		return int(h.Codes[1]), true
	}
	if len(h.Codes) == 3 && h.Codes[0] == ExceptCodesInLocal {
		return int(h.Codes[1])<<8 | int(h.Codes[2]), true
	}
	return 0, false
}

// ExtractForkBody creates a new sub-program from a bytecode range within an
// existing program. The sub-program shares the same constants and variable
// names but has its own code slice (the fork body + OP_RETURN_NONE).
func (p *Program) ExtractForkBody(bodyIP, bodyLen int) *Program {
	if p == nil || p.ForkBodies == nil {
		return p.extractForkBody(bodyIP, bodyLen)
	}
	key := forkBodyRange{ip: bodyIP, length: bodyLen}
	if cached, ok := p.ForkBodies.bodies.Load(key); ok {
		return cached.(*Program)
	}
	body := p.extractForkBody(bodyIP, bodyLen)
	if body == nil {
		return nil
	}
	body.ForkBodies = &ForkBodies{}
	body.Cleared = &ClearedNames{}
	stored, _ := p.ForkBodies.bodies.LoadOrStore(key, body)
	return stored.(*Program)
}

func (p *Program) extractForkBody(bodyIP, bodyLen int) *Program {
	bodyEnd, ok := p.forkBodyEnd(bodyIP, bodyLen)
	if !ok {
		return nil
	}

	// Extract the fork body bytecode
	code := make([]byte, bodyLen+1) // +1 for OP_RETURN_NONE
	copy(code, p.Code[bodyIP:bodyEnd])
	code[bodyLen] = byte(OP_RETURN_NONE) // Implicit return at end of fork body

	// OP_TRY_EXCEPT / OP_TRY_FINALLY / OP_END_FINALLY operands are ABSOLUTE
	// handler IPs in the parent program's coordinates; the extracted body starts
	// at 0, so they must be rebased or identify the wrong handler in the
	// sub-program.
	// Relative operands (OP_JUMP family) need no adjustment.
	if !rebaseAbsoluteIPs(code[:bodyLen], bodyIP) {
		return nil
	}

	// Adjust line info for the sub-program
	var lineInfo []LineEntry
	for _, entry := range p.LineInfo {
		if entry.StartIP >= bodyIP && entry.StartIP < bodyEnd {
			lineInfo = append(lineInfo, LineEntry{
				StartIP: entry.StartIP - bodyIP,
				Line:    entry.Line,
				Hot:     entry.Hot,
			})
		}
	}

	var continueTargets []int
	for _, target := range p.ContinueTargets {
		if target >= bodyIP && target < bodyEnd {
			continueTargets = append(continueTargets, target-bodyIP)
		}
	}
	var propertyAssignmentResults []int
	for _, target := range p.PropertyAssignmentResults {
		if target >= bodyIP && target < bodyEnd {
			propertyAssignmentResults = append(propertyAssignmentResults, target-bodyIP)
		}
	}

	var handlerLines []LineEntry
	for _, entry := range p.HandlerLines {
		if entry.StartIP >= bodyIP && entry.StartIP < bodyEnd {
			handlerLines = append(handlerLines, LineEntry{StartIP: entry.StartIP - bodyIP, Line: entry.Line})
		}
	}

	origin := p.Origin
	origin.Fork = -1
	if local := p.forkIndexAt(bodyIP); local != 0 && p.Origin.Fork >= 0 {
		// A nested fork instruction lies inside its parent's body, so the
		// parent's local numbering continues the whole program's.
		origin.Fork = p.Origin.Fork + local
	}
	return &Program{
		Origin:                    origin,
		Code:                      code,
		Constants:                 p.Constants, // Share constants
		VarNames:                  p.VarNames,  // Share variable names
		LineInfo:                  lineInfo,
		HandlerLines:              handlerLines,
		ContinueTargets:           continueTargets,
		PropertyAssignmentResults: propertyAssignmentResults,
		NumLocals:                 p.NumLocals, // Same local count (inherit all vars)
		Source:                    p.Source,
		BuiltinSlots:              p.BuiltinSlots,
		FrameBindings:             p.FrameBindings,
		BuiltinLayout:             p.BuiltinLayout,
		// Same constants, same classification and the same call-site slots.
		BuiltinPropertyConstants: p.BuiltinPropertyConstants,
		WaifPropertyKeys:         p.WaifPropertyKeys,
		CallSites:                p.CallSites.fork(bodyIP),
		ForkSources:              p.ForkSources,
	}
}

// forkBodyEnd is the common validation path for extraction and fork metadata.
func (p *Program) forkBodyEnd(bodyIP, bodyLen int) (int, bool) {
	if p == nil || bodyIP < 0 || bodyLen < 0 || bodyIP > len(p.Code) || bodyLen > len(p.Code)-bodyIP {
		return 0, false
	}
	bodyEnd := bodyIP + bodyLen
	if !instructionRangeHasBoundaries(p.Code, bodyIP, bodyEnd) {
		return 0, false
	}
	return bodyEnd, true
}

func instructionRangeHasBoundaries(code []byte, start, end int) bool {
	foundStart := start == 0
	foundEnd := end == 0
	for ip := 0; ip < len(code); {
		if ip == start {
			foundStart = true
		}
		if ip == end {
			foundEnd = true
		}
		op := OpCode(code[ip])
		if op.String() == "UNKNOWN" {
			return false
		}
		ip++
		operandCount := instructionOperandCount(op, code[ip:])
		if operandCount > len(code)-ip {
			return false
		}
		ip += operandCount
		if ip > end && !foundEnd {
			return false
		}
	}
	if len(code) == end {
		foundEnd = true
	}
	return foundStart && foundEnd
}

// rebaseAbsoluteIPs walks the instruction stream and subtracts bodyIP from
// absolute handler targets and unwind-jump destinations. Nested
// fork bodies in the range are rebased into this program's coordinates too; a
// later extraction of the nested body subtracts its own bodyIP, which composes
// to the correct final coordinates.
func rebaseAbsoluteIPs(code []byte, bodyIP int) bool {
	for ip := 0; ip < len(code); {
		op := OpCode(code[ip])
		ip++
		operandCount := instructionOperandCount(op, code[ip:])
		if operandCount > len(code)-ip {
			operandCount = len(code) - ip
		}
		switch op {
		case OP_UNWIND_JUMP:
			if !rebaseWide(code, ip, bodyIP) {
				return false
			}
		case OP_TRY_FINALLY, OP_END_FINALLY:
			if operandCount == 2 {
				if !rebaseShort(code, ip, bodyIP) {
					return false
				}
			}
		case OP_TRY_FINALLY_WIDE, OP_END_FINALLY_WIDE:
			if operandCount == 4 {
				if !rebaseWide(code, ip, bodyIP) {
					return false
				}
			}
		case OP_TRY_EXCEPT, OP_TRY_EXCEPT_WIDE, OP_TRY_EXCEPT_LOCAL_WIDE:
			// Operands: numClauses, then per clause:
			// numCodes, codes..., var+1, handlerIP (short or uint32).
			end := ip + operandCount
			clauses := ExceptClauseCount(code[ip])
			pos := ip + 1
			ipBytes := 2
			if op == OP_TRY_EXCEPT_WIDE || op == OP_TRY_EXCEPT_LOCAL_WIDE {
				ipBytes = 4
			}
			varBytes := 1
			if op == OP_TRY_EXCEPT_LOCAL_WIDE {
				varBytes = 2
			}
			for c := 0; c < clauses && pos < end; c++ {
				ipPos := pos + 1 + int(code[pos]) + varBytes
				if ipPos+ipBytes > end {
					break
				}
				if ipBytes == 2 {
					if !rebaseShort(code, ipPos, bodyIP) {
						return false
					}
				} else if !rebaseWide(code, ipPos, bodyIP) {
					return false
				}
				pos = ipPos + ipBytes
			}
		}
		ip += operandCount
	}
	return true
}

// rebaseShort rewrites the 2-byte big-endian value at code[i:i+2] minus delta.
func rebaseShort(code []byte, i, delta int) bool {
	v := decodeAbsoluteShort(code[i], code[i+1]) - delta
	if v < 0 || v > len(code) {
		return false
	}
	code[i] = byte(uint16(v) >> 8)
	code[i+1] = byte(uint16(v) & 0xFF)
	return true
}

func rebaseWide(code []byte, i, delta int) bool {
	v := int(decodeAbsoluteWide(code[i:i+4])) - delta
	if v < 0 || v > len(code) {
		return false
	}
	code[i] = byte(uint32(v) >> 24)
	code[i+1] = byte(uint32(v) >> 16)
	code[i+2] = byte(uint32(v) >> 8)
	code[i+3] = byte(uint32(v))
	return true
}

func decodeAbsoluteShort(hi, lo byte) int {
	return int(uint16(hi)<<8 | uint16(lo))
}

func decodeAbsoluteWide(encoded []byte) uint32 {
	return uint32(encoded[0])<<24 |
		uint32(encoded[1])<<16 |
		uint32(encoded[2])<<8 |
		uint32(encoded[3])
}
