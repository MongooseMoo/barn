package compiler

import (
	"errors"
	"fmt"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/internal/slotop"
	"github.com/MongooseMoo/barn/ir"
	"github.com/MongooseMoo/barn/types"
)

// UnknownBuiltinError is returned by the compiler when a verb references a
// builtin function name that the registry does not know. It carries the name
// and source line so callers (e.g. set_verb_code) can format the error exactly
// as ToastStunt does: "Line N:  Unknown built-in function: NAME".
type UnknownBuiltinError struct {
	Name     string
	Position ir.Position
}

func (e *UnknownBuiltinError) Error() string {
	return fmt.Sprintf("unknown built-in function: %s", e.Name)
}

// lowerer lowers one validated semantic program to bytecode.
type lowerer struct {
	program               *bytecode.Program
	callPCs               []int
	constants             map[string]int       // Constant deduplication (exact typed value -> index)
	variables             map[string]int       // Source variable name -> index mapping
	internalVariables     map[string]int       // Compiler-only local name -> index mapping
	loops                 []loopContext        // Loop context stack for break/continue
	unknownCalls          bool                 // See loweringOptions.
	handlerDepth          int                  // Active handlers in the current activation
	tempCount             int                  // Counter for unique temporary variable names
	legacyLoopResults     bool                 // Rebuild only: keep old persisted loop code and slots.
	eagerStringLoops      bool                 // Rebuild only: use the previous iterator setup.
	reuseTemps            bool                 // Free each construct's temporaries when it ends (see acquireTemp)
	liveTemps             int                  // Temporaries held by unfinished constructs, when reuseTemps
	wideLocals            bool                 // Local operands are uint16 behind OP_WIDE_LOCALS (see lowerProgram)
	propertyAssignDepth   int                  // Active property-assignment nesting depth for reusable temp slots
	scatterDepth          int                  // Active scatter-assignment nesting depth for reusable temp slots
	collectionAssignDepth int                  // Active index/range-assignment nesting depth for reusable temp slots
	registry              map[string]int       // Immutable builtin name-to-ID view
	indexContextVar       int                  // Variable slot used by index-boundary compilation (-1 = none)
	indexBoundaryContext  indexBoundaryContext // Whether map boundaries resolve as keys or positions
	lastLine              int                  // Last emitted line number for LineInfo deduplication
	lines                 *statementLines      // Toast line of each statement; nil numbers by source position
	statementLine         int                  // Toast line of the statement or except arm being compiled
	err                   error                // First overflow/limit error; checked at Compile boundaries
	importLayout          *barnImportLayout    // Set only while converting a native checkpoint.
	forks                 []*ir.ForkStmt       // Fork statements in the order their instructions were emitted
	spellings             map[string]string    // Canonical name -> Toast's spelling (ir.VariableSpellings); nil keeps the first declared
	// bound holds the variables a finished top-level `name = expr;` statement
	// assigned: every later read of one finds it bound (MOO never unbinds a
	// variable), so the read cannot raise E_VARNF. See compileCallArgs.
	bound       map[string]bool
	privateUses map[ir.Node]*slotop.Plan
	aliasEnds   map[*ir.AssignExpr]*slotop.Plan
	lastUse     map[string]int
	verbBody    []ir.Stmt
	mentions    map[string]int
}

type loweringOptions struct {
	importing             bool
	eagerStringLoops      bool
	legacyLoopResults     bool
	keepPerConstructTemps bool
	// declaredSpellings names each variable as lowering first declares it,
	// as Barn did before ir.VariableSpellings: Rebuild only, for a task saved then.
	declaredSpellings bool
	// variables are declared before the program's own. A saved fork body is
	// lowered alone, but its frame holds its whole verb's variables.
	variables []string
	// unknownCalls compiles a call to a builtin the server lacks as
	// call_function("name", @args), as Toast does when it reads a saved task.
	unknownCalls bool
}

// MatchLegacyLoopResults rebuilds the earlier loop layout and returns a
// candidate only if it matches the saved frame. Before temporary reuse,
// exhausting the narrow slots selected wide operands directly.
func (c *Compiler) MatchLegacyLoopResults(source []string, origin bytecode.Origin, matches func(*bytecode.Program) bool) *bytecode.Program {
	opts := loweringOptions{eagerStringLoops: true}
	program, err := c.rebuild(source, origin, opts)
	if err == nil && matches(program) {
		return program
	}
	opts.legacyLoopResults = true
	program, err = c.rebuild(source, origin, opts)
	if err == nil && matches(program) {
		return program
	}
	opts.keepPerConstructTemps = true
	program, err = c.rebuild(source, origin, opts)
	if err == nil && matches(program) {
		return program
	}
	return nil
}

// MatchDeclaredSpellings rebuilds source with each variable spelled as
// lowering first declared it, as Barn named variables before it took Toast's
// spelling (ir.VariableSpellings), in the current layout and then each earlier
// loop layout. It returns a candidate only if it matches the saved frame, so a
// task saved before that change restores with the names it ran under.
func (c *Compiler) MatchDeclaredSpellings(source []string, origin bytecode.Origin, matches func(*bytecode.Program) bool) *bytecode.Program {
	for _, opts := range []loweringOptions{
		{declaredSpellings: true, eagerStringLoops: true},
		{declaredSpellings: true, legacyLoopResults: true},
		{declaredSpellings: true, legacyLoopResults: true, keepPerConstructTemps: true},
	} {
		program, err := c.rebuild(source, origin, opts)
		if err == nil && matches(program) {
			return program
		}
	}
	return nil
}

// lowerProgram lowers validated IR. It keeps the original layout for
// programs that fit in 256 slots. When the temporaries exhaust those slots, it
// first tries reusing them.
// Programs that still overflow are lowered with uint16 local operands.
// A bool sets only the original import-layout option.
func lowerProgram[T bool | loweringOptions](registry map[string]int, lines *statementLines, program *ir.Program, options T) (*lowerer, *bytecode.Program, error) {
	var opts loweringOptions
	switch value := any(options).(type) {
	case bool:
		opts.importing = value
	case loweringOptions:
		opts = value
	}
	lower, compiled, err := lowerWithOptions(registry, lines, program, opts, false, false)
	if !opts.keepPerConstructTemps && errors.Is(err, errTooManyTemporaries) {
		lower, compiled, err = lowerWithOptions(registry, lines, program, opts, false, true)
	}
	if errors.Is(err, errTooManyLocals) || errors.Is(err, errTooManyTemporaries) {
		lower, compiled, err = lowerWithOptions(registry, lines, program, opts, true, false)
		if errors.Is(err, errTooManyLocals) || errors.Is(err, errTooManyTemporaries) {
			err = fmt.Errorf("too many local variables (max %d including compiler temporaries)", bytecode.MaxWideLocals)
		}
	}
	return lower, compiled, err
}

func lowerOnce(registry map[string]int, lines *statementLines, program *ir.Program, importing, wideLocals, reuseTemps bool) (*lowerer, *bytecode.Program, error) {
	return lowerWithOptions(registry, lines, program, loweringOptions{importing: importing}, wideLocals, reuseTemps)
}

func lowerWithOptions(registry map[string]int, lines *statementLines, program *ir.Program, opts loweringOptions, wideLocals, reuseTemps bool) (*lowerer, *bytecode.Program, error) {
	lower := newLowerer(registry)
	lower.lines = lines
	lower.wideLocals = wideLocals
	lower.unknownCalls = opts.unknownCalls
	lower.legacyLoopResults = opts.legacyLoopResults
	lower.eagerStringLoops = opts.eagerStringLoops || opts.legacyLoopResults
	if !opts.declaredSpellings {
		lower.spellings = ir.VariableSpellings(program)
	}
	lower.reuseTemps = reuseTemps
	for _, name := range opts.variables {
		lower.declareVariable(name)
	}
	if opts.importing {
		lower.importLayout = newBarnImportLayout()
	}
	compiled, err := lower.compileValidatedProgram(program)
	return lower, compiled, err
}

func newLowerer(registry map[string]int) *lowerer {
	return &lowerer{
		program: &bytecode.Program{
			Code:      make([]byte, 0, 256),
			Constants: make([]types.Value, 0, 32),
			VarNames:  make([]string, 0, 16),
			LineInfo:  make([]bytecode.LineEntry, 0, 32),
		},
		constants:         make(map[string]int),
		variables:         make(map[string]int),
		internalVariables: make(map[string]int),
		loops:             make([]loopContext, 0, 8),
		registry:          registry,
		indexContextVar:   -1,
	}
}

// noteBound records the variable a finished top-level statement assigned,
// when it is a plain `name = expr;`.
func (c *lowerer) noteBound(stmt ir.Stmt) {
	expr, ok := stmt.(*ir.ExprStmt)
	if !ok {
		return
	}
	assign, ok := expr.Expr.(*ir.AssignExpr)
	if !ok {
		return
	}
	if target, ok := assign.Target.(*ir.VariableTarget); ok {
		if c.bound == nil {
			c.bound = make(map[string]bool)
		}
		c.bound[canonicalIdentifier(target.Name)] = true
	}
}

// compileProgram compiles a semantic verb program to bytecode.
// An implicit "return 0" is appended if no explicit return is present (MOO verbs
// return 0 by default). When the last statement is a loop, its result value
// (from break expr or default 0) is used as the implicit return value.
// VarNames is populated from the compiler's variable table.
func (c *lowerer) compileProgram(program *ir.Program) (*bytecode.Program, error) {
	if err := ir.Validate(program); err != nil {
		return nil, err
	}
	return c.compileValidatedProgram(program)
}

func (c *lowerer) compileValidatedProgram(program *ir.Program) (*bytecode.Program, error) {
	stmts := program.Statements
	c.verbBody = stmts
	c.program.EntryLookup = isEntryLookup(stmts)

	if len(stmts) > 0 {
		// Compile all but the last statement using compileBlock (which pops loop results)
		for i, stmt := range stmts[:len(stmts)-1] {
			c.planAlias(stmts[i:], false)
			if err := c.compileBlock([]ir.Stmt{stmt}); err != nil {
				return nil, err
			}
			c.noteBound(stmt)
		}

		// Compile the last statement directly (without auto-pop for loops)
		last := stmts[len(stmts)-1]
		if err := c.compileNode(last); err != nil {
			return nil, err
		}

		// Check for accumulated overflow errors
		if c.err != nil {
			return nil, c.err
		}

		// If the last statement is a loop, it pushed its result onto the stack.
		// Use bytecode.OP_RETURN to return that value.
		if isLoopStmt(last) {
			c.emit(bytecode.OP_RETURN)
		} else {
			c.emit(bytecode.OP_RETURN_NONE)
		}
	} else {
		c.emit(bytecode.OP_RETURN_NONE)
	}

	// VarNames is already populated by declareVariable via compileBlock,
	// but ensure the mapping is complete by building from the variables map.
	// The compiler's declareVariable already appends to program.VarNames in order,
	// so program.VarNames[idx] == name for all entries in c.variables.
	// No extra work needed here — VarNames is populated incrementally.
	if len(c.internalVariables) != 0 {
		if err := c.program.CompactInternalLocals(c.slotCount() - len(c.internalVariables)); err != nil {
			return nil, err
		}
	}
	c.program.ClassifyPropertyConstants()
	c.program.ClassifyFrameBindings()
	c.program.CallSites = bytecode.NewCallSites(c.callPCs)
	c.program.ForkBodies = &bytecode.ForkBodies{}
	c.program.Cleared = &bytecode.ClearedNames{}

	return c.program, nil
}

// compileNode dispatches compilation based on node type
func (c *lowerer) compileNode(node ir.Node) error {
	// Bail out early if an overflow error has been recorded
	if c.err != nil {
		return c.err
	}

	// Program validation supplies non-nil nodes; keep this internal guard.
	if node == nil {
		return fmt.Errorf("nil semantic node")
	}
	if c.importLayout != nil {
		finish := c.importLayout.enter(c, node)
		defer finish()
	}
	if c.reuseTemps {
		defer func(live int) { c.liveTemps = live }(c.liveTemps)
	}

	// Track source line for runtime error reporting
	c.trackLine(node)

	switch n := node.(type) {
	// Expressions
	case *ir.LiteralExpr:
		return c.compileLiteral(n)
	case *ir.IdentifierExpr:
		return c.compileIdentifier(n)
	case *ir.UnaryExpr:
		return c.compileUnary(n)
	case *ir.BinaryExpr:
		return c.compileBinary(n)
	case *ir.TernaryExpr:
		return c.compileTernary(n)
	case *ir.AssignExpr:
		return c.compileAssign(n)
	case *ir.BuiltinCallExpr:
		return c.compileBuiltinCall(n)
	case *ir.IndexExpr:
		return c.compileIndex(n)
	case *ir.RangeExpr:
		return c.compileRange(n)
	case *ir.IndexBoundaryExpr:
		return c.compileIndexBoundary(n)
	case *ir.PropertyExpr:
		return c.compileProperty(n)
	case *ir.VerbCallExpr:
		return c.compileVerbCall(n)
	case *ir.SpliceExpr:
		return c.compileSplice(n)
	case *ir.CatchExpr:
		return c.compileCatch(n)
	case *ir.ListExpr:
		return c.compileList(n)
	case *ir.ListRangeExpr:
		return c.compileListRange(n)
	case *ir.MapExpr:
		return c.compileMap(n)

	// Statements
	case *ir.EmptyStmt:
		return nil
	case *ir.ExprStmt:
		return c.compileExprStmt(n)
	case *ir.IfStmt:
		return c.compileIf(n)
	case *ir.WhileStmt:
		return c.compileWhile(n)
	case *ir.CollectionLoopStmt:
		return c.compileCollectionLoop(n)
	case *ir.RangeLoopStmt:
		return c.compileRangeLoop(n)
	case *ir.BreakStmt:
		return c.compileBreak(n)
	case *ir.ContinueStmt:
		return c.compileContinue(n)
	case *ir.ReturnStmt:
		return c.compileReturn(n)
	case *ir.TryStmt:
		return c.compileTry(n)
	case *ir.ForkStmt:
		return c.compileFork(n)

	default:
		return fmt.Errorf("unknown node type: %T", node)
	}
}
