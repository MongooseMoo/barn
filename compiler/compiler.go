// Package compiler owns complete MOO source compilation.
package compiler

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"math"
	"sort"
	"strings"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/ir"
	"github.com/MongooseMoo/barn/parser"
	"github.com/MongooseMoo/barn/sourcekey"
)

// Diagnostic is a source-located syntax or bytecode compilation failure.
type Diagnostic struct {
	Stage    DiagnosticStage
	Position ir.Position
	Message  string
	Detail   error
}

type DiagnosticStage uint8

const (
	SyntaxStage DiagnosticStage = iota
	BytecodeStage
)

func (d Diagnostic) Error() string {
	line := d.Position.Line
	if line < 1 {
		line = 1
	}
	return fmt.Sprintf("Line %d:  %s", line, d.Message)
}

// Compiler owns one immutable builtin-ID view and its bounded source cache.
type Compiler struct {
	pureBuiltins []bool
	builtinIDs   map[string]int
	cache        *programCache
	layout       [32]byte
	// olderLayouts fingerprints each proper ID prefix of this layout: the
	// layouts this registry had before builtins were appended to it.
	olderLayouts map[[32]byte]bool
}

// New constructs a compiler for one builtin registry layout.
func New(builtinIDs map[string]int) *Compiler {
	return NewWithReservedBuiltinIDs(builtinIDs, nil)
}

// NewWithReservedBuiltinIDs preserves named ABI slots in layout fingerprints
// without making unavailable builtins resolvable in source.
func NewWithReservedBuiltinIDs(builtinIDs, reservedIDs map[string]int) *Compiler {
	return NewWithBuiltinEffects(builtinIDs, reservedIDs, nil)
}

// NewWithBuiltinEffects binds the same immutable layout to its pure builtin IDs.
func NewWithBuiltinEffects(builtinIDs, reservedIDs map[string]int, pure []bool) *Compiler {
	snapshot := make(map[string]int, len(builtinIDs))
	for name, id := range builtinIDs {
		snapshot[canonicalIdentifier(name)] = id
	}
	layoutIDs := snapshot
	if len(reservedIDs) > 0 {
		layoutIDs = maps.Clone(snapshot)
		for name, id := range reservedIDs {
			layoutIDs[canonicalIdentifier(name)] = id
		}
	}
	ids := make([]int, 0, len(layoutIDs))
	names := make([]string, 0, len(layoutIDs))
	for name, id := range layoutIDs {
		ids = append(ids, id)
		names = append(names, name)
	}
	sort.Ints(ids)
	sort.Strings(names)
	type layoutEntry struct {
		id   int
		line string
	}
	entries := make([]layoutEntry, 0, len(names))
	var size int
	for _, name := range names {
		id := layoutIDs[name]
		line := fmt.Sprintf("%s:%d\n", name, id)
		entries = append(entries, layoutEntry{id: id, line: line})
		size += len(line)
	}
	buffer := make([]byte, 0, size)
	fingerprint := func(bound int) [32]byte {
		buffer = buffer[:0]
		for _, entry := range entries {
			if entry.id < bound {
				buffer = append(buffer, entry.line...)
			}
		}
		return sha256.Sum256(buffer)
	}
	olderLayouts := make(map[[32]byte]bool, len(ids))
	for i := 1; i < len(ids); i++ {
		if i == 1 || ids[i] != ids[i-1] {
			olderLayouts[fingerprint(ids[i])] = true
		}
	}
	return &Compiler{
		pureBuiltins: append([]bool(nil), pure...),
		builtinIDs:   snapshot,
		cache:        newProgramCache(mooCacheCapacity),
		layout:       fingerprint(math.MaxInt),
		olderLayouts: olderLayouts,
	}
}

// Accepts rejects compiled bytecode whose builtin IDs belong to another layout.
// Bytecode compiled before builtins were appended is accepted: every ID it
// uses still names the same builtin.
func (c *Compiler) Accepts(program *bytecode.Program) bool {
	return program != nil && (program.BuiltinLayout == [32]byte{} || program.BuiltinLayout == c.layout || c.olderLayouts[program.BuiltinLayout])
}

// RanAs reports whether a task saved with fingerprint ran program, compiled
// here from the same source. Appending builtins changes the layout, and so
// every program's fingerprint, without changing any ID a program uses (see
// Accepts); a fingerprint taken under an older layout of this registry is
// accepted when the program is otherwise the same.
func (c *Compiler) RanAs(program *bytecode.Program, fingerprint [32]byte) bool {
	if program.Fingerprint() == fingerprint {
		return true
	}
	older := *program
	for layout := range c.olderLayouts {
		older.BuiltinLayout = layout
		if older.Fingerprint() == fingerprint {
			return true
		}
	}
	return false
}

// CompileMOO parses, lowers, source-attaches, and caches one MOO verb body.
// It hashes the full source to find the cache entry; callers on the verb-call
// hot path should hold a precomputed key and use CompileMOOWithKey instead.
func (c *Compiler) CompileMOO(sourceLines []string) (*bytecode.Program, []Diagnostic) {
	return c.CompileMOOWithKey(sourceLines, sourcekey.Of(sourceLines))
}

// CompileMOOWithKey is CompileMOO for callers that already hold the content key
// of these exact source lines (db/store carries one on every verb, refreshed by
// every code write). An unset key is computed here, so callers with source that
// has no stored key — eval strings, sources built from MOO values — may pass the
// zero Key.
//
// The key MUST be the key of sourceLines: it is the sole cache identity, so a
// key that describes different source serves that other source's program.
func (c *Compiler) CompileMOOWithKey(sourceLines []string, key sourcekey.Key) (*bytecode.Program, []Diagnostic) {
	if !key.IsSet() {
		key = sourcekey.Of(sourceLines)
	}
	return c.compileWithKey(key, func() (*bytecode.Program, []Diagnostic) {
		source := strings.Join(sourceLines, "\n")
		program, diagnostics := c.parseMOO(source)
		if len(diagnostics) != 0 {
			return nil, diagnostics
		}
		return c.compileParsedMOO(sourceLines, source, program, loweringOptions{})
	})
}

// ParseValidatedMOO returns a fresh syntax tree after checking that the source
// compiles. Only the bytecode is cached. A cold compile lowers this same tree.
func (c *Compiler) ParseValidatedMOO(sourceLines []string) (string, *ir.Program, []Diagnostic) {
	source := strings.Join(sourceLines, "\n")
	program, diagnostics := c.parseMOO(source)
	if len(diagnostics) != 0 {
		return "", nil, diagnostics
	}
	_, diagnostics = c.compileWithKey(sourcekey.Of(sourceLines), func() (*bytecode.Program, []Diagnostic) {
		return c.compileParsedMOO(sourceLines, source, program, loweringOptions{})
	})
	if len(diagnostics) != 0 {
		return "", nil, diagnostics
	}
	return source, program, nil
}

func (c *Compiler) compileWithKey(key sourcekey.Key, compile func() (*bytecode.Program, []Diagnostic)) (*bytecode.Program, []Diagnostic) {
	if program, ok := c.cache.get(key); ok {
		return program, nil
	}
	program, call, owner := c.cache.beginCompile(key)
	if program != nil {
		return program, nil
	}
	if !owner {
		return call.wait()
	}
	return c.cache.runCompile(key, call, compile)
}

func (c *Compiler) parseMOO(source string) (*ir.Program, []Diagnostic) {
	program, parseErrors := parser.NewParser(source).ParseValidatedProgramWithDiagnostics(func(name string, pos ir.Position) error {
		if _, ok := c.builtinIDs[canonicalIdentifier(name)]; !ok {
			return &UnknownBuiltinError{Name: name, Position: pos}
		}
		return nil
	})
	if len(parseErrors) != 0 {
		diagnostics := make([]Diagnostic, len(parseErrors))
		for i, err := range parseErrors {
			var validation *ir.ValidationError
			if errors.As(err.Detail, &validation) {
				diagnostics[i] = compileDiagnostic(validation)
			} else {
				diagnostics[i] = syntaxDiagnostic(err)
			}
		}
		return nil, diagnostics
	}
	return program, nil
}

func (c *Compiler) compileParsedMOO(sourceLines []string, source string, program *ir.Program, opts loweringOptions) (*bytecode.Program, []Diagnostic) {
	elseIfArms := parser.ElseIfArms(source, program)
	lower, compiled, err := lowerProgram(c.builtinIDs, numberStatements(program, elseIfArms), program, opts)
	if err == nil {
		compiled.ForkSources, err = forkSources(elseIfArms, lower.forks)
	}
	if err != nil {
		return nil, []Diagnostic{compileDiagnostic(err)}
	}
	compiled.Source = append([]string(nil), sourceLines...)
	compiled.BuiltinLayout = c.layout
	compiled.ClassifyEffects(c.pureBuiltins)
	return compiled, nil
}

// forkSources returns, for each fork statement in forks (the order the
// lowerer emitted their instructions), its body as Toast writes a queued
// forked task's code: the unparse of the fork vector, fully parenthesized and
// not indented (db_io.cc dbio_write_forked_program). Floats are spelled exactly, as
// in stored verb code, so the saved body compiles to the same values.
func forkSources(elseIfArms map[*ir.IfStmt]bool, forks []*ir.ForkStmt) ([][]string, error) {
	if len(forks) == 0 {
		return nil, nil
	}
	options := parser.FormatOptions{
		FullyParenthesized: true,
		Unindented:         true,
		ElseIfArms:         elseIfArms,
	}
	sources := make([][]string, len(forks))
	for index, fork := range forks {
		lines, err := parser.FormatUncheckedWith(&ir.Program{Statements: fork.Body}, options)
		if err != nil {
			return nil, err
		}
		sources[index] = lines
	}
	return sources, nil
}

// LowerUnknownBuiltinCalls rewrites verb source read from a database the way
// Toast's loader compiles it: each call to a builtin this registry lacks becomes
// call_function("name", @args), with one warning per call carrying the text
// set_verb_code rejects the same call with. The result is in the form Toast
// writes a program to its database: fully parenthesized and unindented
// (db_io.cc dbio_write_program). Source that lowers nothing, or does not
// parse, returns nil lines and the caller keeps the original.
func (c *Compiler) LowerUnknownBuiltinCalls(sourceLines []string) ([]string, []Diagnostic) {
	var warnings []Diagnostic
	source := strings.Join(sourceLines, "\n")
	program, err := parser.NewParser(source).ParseStoredProgram(func(name string, pos ir.Position) bool {
		if _, ok := c.builtinIDs[canonicalIdentifier(name)]; ok {
			return false
		}
		warnings = append(warnings, compileDiagnostic(&UnknownBuiltinError{Name: name, Position: pos}))
		return true
	})
	if err != nil || len(warnings) == 0 {
		return nil, nil
	}
	lowered, err := parser.FormatMOOWith(program, parser.FormatOptions{
		FullyParenthesized: true,
		Unindented:         true,
		ElseIfArms:         parser.ElseIfArms(source, program),
	})
	if err != nil {
		return nil, nil
	}
	return lowered, warnings
}

func syntaxDiagnostic(err error) Diagnostic {
	var parseError *parser.ParseError
	if errors.As(err, &parseError) {
		var unknownBuiltin *UnknownBuiltinError
		if errors.As(parseError.Detail, &unknownBuiltin) {
			return compileDiagnostic(unknownBuiltin)
		}
		return Diagnostic{
			Stage:    SyntaxStage,
			Position: parseError.Position,
			Message:  parseError.Msg,
			Detail:   parseError.Detail,
		}
	}
	return Diagnostic{Stage: SyntaxStage, Position: ir.Position{Line: 1}, Message: err.Error(), Detail: err}
}

func compileDiagnostic(err error) Diagnostic {
	var validation *ir.ValidationError
	if errors.As(err, &validation) {
		return Diagnostic{Stage: BytecodeStage, Position: validation.Position, Message: validation.Error(), Detail: err}
	}
	var unknownBuiltin *UnknownBuiltinError
	if errors.As(err, &unknownBuiltin) {
		return Diagnostic{
			Stage:    BytecodeStage,
			Position: unknownBuiltin.Position,
			Message:  "Unknown built-in function: " + unknownBuiltin.Name,
			Detail:   err,
		}
	}
	return Diagnostic{Stage: BytecodeStage, Position: ir.Position{Line: 1}, Message: err.Error(), Detail: err}
}
