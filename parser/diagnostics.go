package parser

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/MongooseMoo/barn/ir"
)

// ParseError retains the complete offending source position. Msg remains the
// line-only MOO-facing diagnostic text; Detail preserves its specific cause.
type ParseError struct {
	Position ir.Position
	Msg      string
	Detail   error
}

func (e *ParseError) Error() string { return e.Msg }
func (e *ParseError) Unwrap() error { return e.Detail }

// ParseProgram returns no program if any diagnostic exists. errors.As/Is can
// inspect individual causes; ParseProgramWithDiagnostics exposes the full list.
func (p *Parser) ParseProgram() (*ir.Program, error) {
	program, diagnostics := p.ParseProgramWithDiagnostics(nil)
	if len(diagnostics) == 0 {
		return program, nil
	}
	if len(diagnostics) == 1 {
		return nil, diagnostics[0]
	}
	errs := make([]error, len(diagnostics))
	for i, diagnostic := range diagnostics {
		errs[i] = diagnostic
	}
	return nil, errors.Join(errs...)
}

// ParseStoredProgram parses verb source read from a database. Toast's loader
// gives the parser a warning callback (db_io.cc parser_client), so a call to a
// builtin that unknown reports missing compiles as call_function("name", @args)
// instead of failing (parser.y, tID '(' arglist ')'). unknown is asked once per
// call, at its closing token, and owns the warning. Every other diagnostic
// still fails the parse.
func (p *Parser) ParseStoredProgram(unknown func(string, ir.Position) bool) (*ir.Program, error) {
	p.lowerBuiltin = unknown
	defer func() { p.lowerBuiltin = nil }()
	return p.ParseProgram()
}

// ParseProgramWithDiagnostics continues only through syntactically complete
// constructs with independent validation errors. It never skips tokens to find
// another statement after a syntax error. checkBuiltin is compiler-owned name
// admission, called at the closing token of a complete builtin call; the
// parser neither owns registry IDs nor implements builtin behavior.
func (p *Parser) ParseProgramWithDiagnostics(checkBuiltin func(string, ir.Position) error) (*ir.Program, []*ParseError) {
	return p.parseProgramWithDiagnostics(checkBuiltin, ir.ValidateNesting)
}

// ParseValidatedProgramWithDiagnostics checks the complete IR before the
// compiler's recursive source analysis and lowering.
func (p *Parser) ParseValidatedProgramWithDiagnostics(checkBuiltin func(string, ir.Position) error) (*ir.Program, []*ParseError) {
	return p.parseProgramWithDiagnostics(checkBuiltin, ir.Validate)
}

func (p *Parser) parseProgramWithDiagnostics(checkBuiltin func(string, ir.Position) error, validate func(*ir.Program) error) (*ir.Program, []*ParseError) {
	p.collecting = true
	p.checkBuiltin = checkBuiltin
	defer func() { p.collecting = false; p.checkBuiltin = nil }()
	var statements []ir.Stmt
	var syntaxError *ParseError
	for p.current.Type != TOKEN_EOF {
		stmt, err := p.parseStatement()
		if p.lexer.lexicalError != nil {
			break
		}
		if err != nil {
			if !errors.As(err, &syntaxError) {
				syntaxError = &ParseError{Position: p.current.Position, Msg: "syntax error", Detail: err}
			}
			break
		}
		statements = append(statements, stmt)
	}
	for _, quoteError := range p.lexer.quoteErrors {
		// A lookahead token beyond the syntax error was never parsed.
		if syntaxError == nil || quoteError.Position.Offset <= syntaxError.Position.Offset {
			p.diagnostics = append(p.diagnostics, quoteError)
		}
	}
	if malformed := p.lexer.malformedNumber; malformed != nil &&
		(syntaxError == nil || malformed.Position.Offset <= syntaxError.Position.Offset) {
		p.diagnostics = append(p.diagnostics, malformed)
	}
	if p.lexer.lexicalError != nil {
		p.diagnostics = append(p.diagnostics, p.lexer.lexicalError)
	}
	if syntaxError != nil {
		p.diagnostics = append(p.diagnostics, syntaxError)
	}
	if len(p.diagnostics) != 0 {
		return nil, p.orderedDiagnostics()
	}
	program := &ir.Program{Statements: statements}
	if err := validate(program); err != nil {
		return nil, []*ParseError{{Position: p.current.Position, Msg: "syntax error", Detail: err}}
	}
	return program, nil
}

func (p *Parser) orderedDiagnostics() []*ParseError {
	sort.SliceStable(p.diagnostics, func(i, j int) bool { return p.diagnostics[i].Position.Offset < p.diagnostics[j].Position.Offset })
	return p.diagnostics
}

func (p *Parser) report(pos ir.Position, message string, cause error) error {
	diagnostic := &ParseError{Position: pos, Msg: message, Detail: cause}
	if !p.collecting {
		return diagnostic
	}
	p.diagnostics = append(p.diagnostics, diagnostic)
	return nil
}

type sourceLoop struct{ names []string }

// Convert the entire expression prefix before checking counts. An invalid
// variable discards the prefix, so it cannot produce secondary count errors.
func (p *Parser) scatterBindings(elements []ir.Expr) ([]ir.Binding, error) {
	bindings := make([]ir.Binding, 0, len(elements))
	for _, element := range elements {
		value := element
		splice, rest := element.(*ir.SpliceExpr)
		if rest {
			value = splice.Expr
		}
		identifier, ok := value.(*ir.IdentifierExpr)
		if !ok {
			return nil, p.report(p.previous.Position, "Scattering assignment targets must be simple variables.", fmt.Errorf("invalid assignment target: %T", element))
		}
		if rest {
			bindings = append(bindings, &ir.RestBinding{Pos: element.Position(), Name: identifier.Name})
		} else {
			bindings = append(bindings, &ir.RequiredBinding{Pos: identifier.Pos, Name: identifier.Name})
		}
	}
	return bindings, nil
}

func (p *Parser) validateScatterBindings(bindings []ir.Binding) error {
	restSeen := false
	for _, binding := range bindings {
		if _, rest := binding.(*ir.RestBinding); rest {
			if restSeen {
				if err := p.report(p.previous.Position, "More than one `@' target in scattering assignment.", nil); err != nil {
					return err
				}
			}
			restSeen = true
		}
	}
	if len(bindings) > ir.MaxScatterBindings {
		return p.report(p.previous.Position, "Too many targets in scattering assignment.", nil)
	}
	return nil
}

func (p *Parser) checkLoopExit(pos ir.Position, name, kind string) error {
	if name == "" && len(p.sourceLoops) != 0 {
		return nil
	}
	for i := len(p.sourceLoops) - 1; i >= 0; i-- {
		for _, candidate := range p.sourceLoops[i].names {
			if candidate != "" && strings.EqualFold(candidate, name) {
				return nil
			}
		}
	}
	if name == "" {
		return p.report(pos, fmt.Sprintf("No enclosing loop for `%s' statement", kind), nil)
	}
	return p.report(pos, fmt.Sprintf("Invalid loop name in `%s' statement: %s", kind, name), nil)
}
