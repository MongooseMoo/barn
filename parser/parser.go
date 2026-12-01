package parser

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/MongooseMoo/barn/ir"
)

// Parser parses MOO source code into language-neutral verb semantics.
type Parser struct {
	lexer        *Lexer
	current      Token
	peek         Token
	previous     Token
	syntaxDepth  int
	collecting   bool
	diagnostics  []*ParseError
	checkBuiltin func(string, ir.Position) error
	lowerBuiltin func(string, ir.Position) bool
	sourceLoops  []sourceLoop
	indexDepth   int

	// A speculative scan classifies brace starts before this source offset.
	// The map holds only the starts that require the optional-scatter rule.
	scannedBracesEnd int
	optionalScatters map[int]struct{}
	// operandGroup marks the next ParseExpression frame as a unary or binary
	// operand, whose parenthesized group shares that frame's depth.
	operandGroup bool
}

// MaxNestingDepth is shared with semantic IR consumers.
const MaxNestingDepth = ir.MaxNestingDepth

func (p *Parser) limitError() error { return ir.ErrMaxNestingDepth }

// NewParser creates a new Parser instance
func NewParser(input string) *Parser {
	p := &Parser{
		lexer: NewLexer(input),
	}
	// Read two tokens to initialize current and peek
	p.nextToken()
	p.nextToken()
	return p
}

// nextToken advances to the next token
func (p *Parser) nextToken() {
	p.previous = p.current
	p.current = p.peek
	p.peek = p.lexer.NextToken()
}

// Precedence levels for operators (higher number = higher precedence)
const (
	PREC_LOWEST         = 0
	PREC_ASSIGNMENT     = 1  // =
	PREC_TERNARY        = 2  // ? |
	PREC_CATCH          = 3  // ` ! =>
	PREC_SPLICE         = 4  // @
	PREC_SCATTER        = 5  // { } =
	PREC_OR             = 6  // || and && (Toast: %left tOR tAND, one level)
	PREC_COMPARISON     = 7  // == != < <= > >= in
	PREC_BITWISE        = 8  // |. &. ^. (Toast: one left-associative level)
	PREC_SHIFT          = 9  // << >>
	PREC_ADDITIVE       = 10 // + -
	PREC_MULTIPLICATIVE = 11 // * / %
	PREC_POWER          = 12 // ^
	PREC_UNARY          = 13 // ! ~ -
	PREC_POSTFIX        = 14 // . : [ ]
)

// nonBinaryPrecedence handles assignment, conditional and postfix syntax.
func nonBinaryPrecedence(t TokenType) int {
	switch t {
	case TOKEN_ASSIGN:
		return PREC_ASSIGNMENT
	case TOKEN_QUESTION:
		return PREC_TERNARY
	case TOKEN_LPAREN, TOKEN_LBRACKET, TOKEN_DOT, TOKEN_COLON:
		return PREC_POSTFIX // Function calls, indexing, property access, and verb calls have high precedence
	default:
		return PREC_LOWEST
	}
}

func semanticUnaryOperator(token TokenType) ir.UnaryOperator {
	switch token {
	case TOKEN_MINUS:
		return ir.UnaryNegate
	case TOKEN_NOT:
		return ir.UnaryNot
	case TOKEN_BITNOT:
		return ir.UnaryBitwiseNot
	default:
		panic(fmt.Sprintf("non-unary token %s", token))
	}
}

// ParseExpression parses an expression
func (p *Parser) ParseExpression(prec int) (ir.Expr, error) {
	operandGroup := p.operandGroup
	p.operandGroup = false
	// Recursive expression calls and enclosing block statements share one
	// budget. A terminal operand is allowed beneath construct 256; another
	// prefix construct is rejected before consuming its token.
	if p.syntaxDepth > MaxNestingDepth {
		return nil, p.limitError()
	}
	if p.syntaxDepth == MaxNestingDepth {
		switch p.current.Type {
		case TOKEN_MINUS, TOKEN_NOT, TOKEN_BITNOT, TOKEN_LPAREN,
			TOKEN_LBRACE, TOKEN_LBRACKET, TOKEN_AT, TOKEN_BACKTICK:
			return nil, p.limitError()
		}
	}
	p.syntaxDepth++
	defer func() { p.syntaxDepth-- }()
	// Parse prefix expression
	var left ir.Expr
	var err error

	switch p.current.Type {
	case TOKEN_INT, TOKEN_FLOAT, TOKEN_STRING, TOKEN_OBJECT, TOKEN_ERROR_LIT:
		left, err = p.parseLiteralExpr()
		if err != nil {
			return nil, err
		}

	case TOKEN_LBRACE:
		// A scatter with optional (?) or rest (@) targets cannot be parsed as a
		// list literal. Toast's '{' scatter '}' '=' expr production (which needs
		// a '?' item) is an operand at any precedence; any other scatter is a
		// list lowered by '=', so it applies only where '=' may follow.
		if p.optionalScatterAhead() {
			left, err = p.parseScatterAssign(PREC_ASSIGNMENT)
			if err != nil {
				return nil, err
			}
			break
		}
		// Parse list expression: {expr, expr, ...}
		// Uses ListExpr to support sub-expressions including splice (@)
		left, err = p.parseListExpr()
		if err != nil {
			return nil, err
		}

	case TOKEN_LBRACKET:
		// Parse map expression: [key -> value, ...]
		// Uses MapExpr to support sub-expressions
		left, err = p.parseMapExpr()
		if err != nil {
			return nil, err
		}

	case TOKEN_IDENTIFIER:
		// Parse identifier
		left = &ir.IdentifierExpr{
			Pos:  p.current.Position,
			Name: p.current.Value,
		}
		p.nextToken()

	case TOKEN_CARET:
		if p.indexDepth == 0 {
			if err := p.report(p.current.Position, "Illegal context for `^' expression.", nil); err != nil {
				return nil, err
			}
		}
		// Parse ^ index marker (first)
		left = &ir.IndexBoundaryExpr{
			Pos:      p.current.Position,
			Boundary: ir.IndexFirst,
		}
		p.nextToken()

	case TOKEN_DOLLAR:
		// Could be:
		// 1. $ as index marker (last) - when used in indexing: list[$]
		// 2. $identifier as system object property: $name => #0.name
		// 3. $identifier(args) as verb call on #0: $name(args) => #0:name(args)
		pos := p.current.Position
		p.nextToken()

		// Check if followed by identifier (dollar notation)
		if p.current.Type == TOKEN_IDENTIFIER {
			propName := p.current.Value
			p.nextToken()

			// Check if followed by '(' - this is a verb call on #0
			// $name(args) => #0:name(args)
			if p.current.Type == TOKEN_LPAREN {
				p.nextToken() // consume '('

				// Parse arguments
				args := []ir.Expr{}
				for p.current.Type != TOKEN_RPAREN && p.current.Type != TOKEN_EOF {
					arg, err := p.parseArgument()
					if err != nil {
						return nil, err
					}
					args = append(args, arg)

					if p.current.Type == TOKEN_COMMA {
						p.nextToken()
					} else if p.current.Type != TOKEN_RPAREN {
						return nil, fmt.Errorf("expected ',' or ')' in verb arguments, got %s", p.current.Type)
					}
				}

				if p.current.Type != TOKEN_RPAREN {
					return nil, fmt.Errorf("expected ')' after verb arguments, got %s", p.current.Type)
				}
				p.nextToken() // consume ')'

				left = &ir.VerbCallExpr{
					Pos:  pos,
					Expr: systemObjectLiteral(pos),
					Verb: propName,
					Args: args,
				}
			} else {
				// $name => #0.name (property access)
				left = &ir.PropertyExpr{
					Pos:      pos,
					Expr:     systemObjectLiteral(pos),
					Property: propName,
				}
			}
		} else {
			// Just $ alone - index marker (last)
			if p.indexDepth == 0 {
				if err := p.report(pos, "Illegal context for `$' expression.", nil); err != nil {
					return nil, err
				}
			}
			left = &ir.IndexBoundaryExpr{
				Pos:      pos,
				Boundary: ir.IndexLast,
			}
		}

	case TOKEN_MINUS, TOKEN_NOT, TOKEN_BITNOT:
		// Parse unary operator
		op := p.current.Type
		pos := p.current.Position
		p.nextToken()
		p.operandGroup = true
		operand, err := p.ParseExpression(PREC_UNARY)
		if err != nil {
			return nil, err
		}
		left = &ir.UnaryExpr{
			Pos:      pos,
			Operator: semanticUnaryOperator(op),
			Operand:  operand,
		}

	case TOKEN_LPAREN:
		// Parse parenthesized expression. A group that is a whole operand adds
		// no semantic construct, so it reuses the operand frame's depth: the
		// fully parenthesized form of an accepted operator chain reparses. The
		// group's own frame is not an operand, so a group directly inside it
		// is charged and recursion stays bounded.
		p.nextToken()
		if operandGroup {
			p.syntaxDepth--
		}
		expr, err := p.ParseExpression(PREC_LOWEST)
		if operandGroup {
			p.syntaxDepth++
		}
		if err != nil {
			return nil, err
		}
		if p.current.Type != TOKEN_RPAREN {
			return nil, fmt.Errorf("expected ')', got %s", p.current.Type)
		}
		p.nextToken()
		left = expr

	case TOKEN_BACKTICK:
		// Parse catch expression: `expr ! codes => default`
		pos := p.current.Position
		p.nextToken()
		expr, err := p.ParseExpression(PREC_ASSIGNMENT)
		if err != nil {
			return nil, err
		}

		// Expect '!' after expression
		if p.current.Type != TOKEN_NOT {
			return nil, fmt.Errorf("expected '!' in catch expression, got %s", p.current.Type)
		}
		p.nextToken()

		codes, isAny, err := p.parseCatchCodes()
		if err != nil {
			return nil, err
		}

		// Check for optional default (=> expr)
		var defaultExpr ir.Expr
		if p.current.Type == TOKEN_FATARROW {
			p.nextToken()
			// The closing quote delimits the default, so it is any expression,
			// assignment included (Toast parser.y `default: tARROW expr`).
			defaultExpr, err = p.ParseExpression(PREC_LOWEST)
			if err != nil {
				return nil, err
			}
		}

		// Expect closing single quote
		if p.current.Type != TOKEN_SQUOTE {
			return nil, fmt.Errorf("expected closing ' in catch expression, got %s", p.current.Type)
		}
		p.nextToken()

		left = &ir.CatchExpr{
			Pos:     pos,
			Expr:    expr,
			Codes:   codes,
			IsAny:   isAny,
			Default: defaultExpr,
		}

	default:
		return nil, fmt.Errorf("unexpected token: %s", p.current.Type)
	}

	// Parse infix expressions
	for {
		spec, binary := binaryOperatorByToken(p.current.Type)
		opPrec := spec.precedence
		if !binary {
			opPrec = nonBinaryPrecedence(p.current.Type)
		}
		if opPrec < prec {
			break
		}
		if binary {
			// The selected record owns recognition, binding and IR meaning.
			pos := p.current.Position
			p.nextToken()

			var right ir.Expr
			p.operandGroup = true
			if spec.associativity == associateRight {
				right, err = p.ParseExpression(opPrec) // Don't increment for right-assoc
			} else {
				right, err = p.ParseExpression(opPrec + 1)
			}
			if err != nil {
				return nil, err
			}
			left = &ir.BinaryExpr{
				Pos:      pos,
				Left:     left,
				Operator: spec.semantic,
				Right:    right,
			}
			continue
		}

		switch p.current.Type {
		case TOKEN_LPAREN:
			// Function call: identifier(args)
			// Only parse as function call if left is an identifier
			ident, ok := left.(*ir.IdentifierExpr)
			if !ok {
				return nil, fmt.Errorf("cannot call non-identifier")
			}
			p.nextToken() // consume '('

			// Parse arguments
			args := []ir.Expr{}
			if p.current.Type != TOKEN_RPAREN {
				for {
					arg, err := p.parseArgument()
					if err != nil {
						return nil, err
					}
					args = append(args, arg)

					if p.current.Type == TOKEN_COMMA {
						p.nextToken()
					} else {
						break
					}
				}
			}

			if p.current.Type != TOKEN_RPAREN {
				return nil, fmt.Errorf("expected ')' after function args, got %s", p.current.Type)
			}
			if p.checkBuiltin != nil {
				if cause := p.checkBuiltin(ident.Name, p.current.Position); cause != nil {
					if err := p.report(p.current.Position, cause.Error(), cause); err != nil {
						return nil, err
					}
				}
			}
			name := ident.Name
			if p.lowerBuiltin != nil && p.lowerBuiltin(ident.Name, p.current.Position) {
				args = append([]ir.Expr{&ir.LiteralExpr{Pos: ident.Pos, Kind: ir.LiteralString, StringValue: ident.Name}}, args...)
				name = "call_function"
			}
			p.nextToken() // consume ')'
			left = &ir.BuiltinCallExpr{Pos: ident.Pos, Name: name, Args: args}

		case TOKEN_LBRACKET:
			pos := p.current.Position
			first, end, err := p.parseIndexOperands()
			if err != nil {
				return nil, err
			}
			if end != nil {
				left = &ir.RangeExpr{Pos: pos, Expr: left, Start: first, End: end}
			} else {
				left = &ir.IndexExpr{Pos: pos, Expr: left, Index: first}
			}

		case TOKEN_DOT:
			// Property access: expr.property or expr.(expr)
			pos := p.current.Position
			p.nextToken() // consume '.'

			// Check for dynamic property access: obj.(expr)
			switch p.current.Type {
			case TOKEN_LPAREN:
				p.nextToken() // consume '('
				propExpr, err := p.ParseExpression(PREC_LOWEST)
				if err != nil {
					return nil, err
				}
				if p.current.Type != TOKEN_RPAREN {
					return nil, fmt.Errorf("expected ')' after dynamic property expression, got %s", p.current.Type)
				}
				p.nextToken() // consume ')'

				left = &ir.PropertyExpr{
					Pos:          pos,
					Expr:         left,
					PropertyExpr: propExpr,
				}
			case TOKEN_COLON:
				// expr.:name is expr.(":name"), the WAIF property prefix
				// (Toast parser.y rule expr '.' ':' tID).
				p.nextToken() // consume ':'
				if p.current.Type != TOKEN_IDENTIFIER {
					return nil, fmt.Errorf("expected property name after '.:', got %s", p.current.Type)
				}
				left = &ir.PropertyExpr{
					Pos:  pos,
					Expr: left,
					PropertyExpr: &ir.LiteralExpr{
						Pos:         p.current.Position,
						Kind:        ir.LiteralString,
						StringValue: ":" + p.current.Value,
					},
				}
				p.nextToken()
			default:
				// Static property access: expr.identifier
				if p.current.Type != TOKEN_IDENTIFIER {
					return nil, fmt.Errorf("expected property name after '.', got %s", p.current.Type)
				}
				propName := p.current.Value
				p.nextToken()

				left = &ir.PropertyExpr{
					Pos:      pos,
					Expr:     left,
					Property: propName,
				}
			}

		case TOKEN_COLON:
			// Verb call: expr:verb(args)
			pos := p.current.Position
			p.nextToken()

			// Verb name can be static or dynamic
			var verbName string
			var verbExpr ir.Expr
			switch p.current.Type {
			case TOKEN_IDENTIFIER:
				verbName = p.current.Value
				p.nextToken()
			case TOKEN_LPAREN:
				// Dynamic verb name: expr:(expr)(args)
				p.nextToken() // consume '('
				var err error
				verbExpr, err = p.ParseExpression(PREC_LOWEST)
				if err != nil {
					return nil, err
				}
				if p.current.Type != TOKEN_RPAREN {
					return nil, fmt.Errorf("expected ')' after dynamic verb name, got %s", p.current.Type)
				}
				p.nextToken() // consume ')'
			default:
				return nil, fmt.Errorf("expected verb name after ':', got %s", p.current.Type)
			}

			// Expect '(' for arguments
			if p.current.Type != TOKEN_LPAREN {
				return nil, fmt.Errorf("expected '(' after verb name, got %s", p.current.Type)
			}
			p.nextToken()

			// Parse arguments
			args := []ir.Expr{}
			for p.current.Type != TOKEN_RPAREN && p.current.Type != TOKEN_EOF {
				arg, err := p.parseArgument()
				if err != nil {
					return nil, err
				}
				args = append(args, arg)

				if p.current.Type == TOKEN_COMMA {
					p.nextToken()
				} else if p.current.Type != TOKEN_RPAREN {
					return nil, fmt.Errorf("expected ',' or ')' in verb arguments, got %s", p.current.Type)
				}
			}

			if p.current.Type != TOKEN_RPAREN {
				return nil, fmt.Errorf("expected ')' after verb arguments, got %s", p.current.Type)
			}
			p.nextToken()

			left = &ir.VerbCallExpr{
				Pos:      pos,
				Expr:     left,
				Verb:     verbName,
				VerbExpr: verbExpr,
				Args:     args,
			}

		case TOKEN_QUESTION:
			// Ternary operator: cond ? then | else
			//
			// Toast's grammar declares `?`/`|` as %nonassoc (parser.y:104,
			// rule `expr '?' expr '|' expr`). The CONSEQUENT (between `?` and the
			// mandatory `|`) may itself be a bare ternary because the `|` delimits
			// it, so it is parsed at PREC_LOWEST. The ELSE branch may NOT be a bare
			// ternary without parentheses, so it is parsed ABOVE ternary precedence.
			// And because the operator is non-associative, a ternary result may not
			// be immediately followed by another `?` (e.g. `a ? b | c ? d | e` is a
			// syntax error in Toast — the alternative must be parenthesized).
			pos := p.current.Position
			p.nextToken()
			thenExpr, err := p.ParseExpression(PREC_LOWEST)
			if err != nil {
				return nil, err
			}
			if p.current.Type != TOKEN_PIPE {
				return nil, fmt.Errorf("expected '|' in ternary, got %s", p.current.Type)
			}
			p.nextToken()
			elseExpr, err := p.ParseExpression(PREC_TERNARY + 1) // non-associative: else is not itself a bare ternary
			if err != nil {
				return nil, err
			}
			left = &ir.TernaryExpr{
				Pos:       pos,
				Condition: left,
				ThenExpr:  thenExpr,
				ElseExpr:  elseExpr,
			}
			// Non-associative: a completed ternary cannot be the condition of
			// another ternary without parentheses. Matches Toast's %nonassoc.
			if p.current.Type == TOKEN_QUESTION {
				return nil, fmt.Errorf("syntax error")
			}

		case TOKEN_ASSIGN:
			// Assignment: target = value
			// Assignment is right-associative with lowest precedence
			pos := p.current.Position
			p.nextToken()
			value, err := p.ParseExpression(PREC_ASSIGNMENT) // Right-associative
			if err != nil {
				return nil, err
			}
			target, err := p.lowerAssignmentTarget(left)
			if err != nil {
				return nil, err
			}
			if target == nil {
				// Consume the diagnosed LHS and its RHS without syntax recovery.
				// Any diagnostic prevents this temporary expression escaping.
				left = &ir.LiteralExpr{Pos: pos, Kind: ir.LiteralInt}
				continue
			}
			left = &ir.AssignExpr{
				Pos:    pos,
				Target: target,
				Value:  value,
			}

		default:
			return left, nil
		}
	}

	return left, err
}

func (p *Parser) parseIndexOperands() (ir.Expr, ir.Expr, error) {
	p.indexDepth++
	defer func() { p.indexDepth-- }()
	p.nextToken()
	first, err := p.ParseExpression(PREC_LOWEST)
	if err != nil {
		return nil, nil, err
	}
	var end ir.Expr
	if p.current.Type == TOKEN_RANGE {
		p.nextToken()
		end, err = p.ParseExpression(PREC_LOWEST)
		if err != nil {
			return nil, nil, err
		}
	}
	if p.current.Type != TOKEN_RBRACKET {
		return nil, nil, fmt.Errorf("expected ']' after index or range, got %s", p.current.Type)
	}
	p.nextToken()
	return first, end, nil
}

func (p *Parser) lowerAssignmentTarget(expr ir.Expr) (ir.Target, error) {
	switch target := expr.(type) {
	case *ir.IdentifierExpr:
		return &ir.VariableTarget{Pos: target.Pos, Name: target.Name}, nil
	case *ir.PropertyExpr:
		return &ir.PropertyTarget{Pos: target.Pos, Object: target.Expr, Name: target.Property, NameExpr: target.PropertyExpr}, nil
	case *ir.IndexExpr:
		collection, err := p.lowerCollectionAssignmentTarget(target.Expr)
		if err != nil || collection == nil {
			return nil, err
		}
		return &ir.IndexTarget{Pos: target.Pos, Collection: collection, Index: target.Index}, nil
	case *ir.RangeExpr:
		collection, err := p.lowerCollectionAssignmentTarget(target.Expr)
		if err != nil || collection == nil {
			return nil, err
		}
		return &ir.RangeTarget{Pos: target.Pos, Collection: collection, Start: target.Start, End: target.End}, nil
	case *ir.ListExpr:
		if len(target.Elements) == 0 {
			return nil, p.report(p.previous.Position, "Empty list in scattering assignment.", nil)
		}
		bindings, err := p.scatterBindings(target.Elements)
		if err != nil || bindings == nil {
			return nil, err
		}
		if err := p.validateScatterBindings(bindings); err != nil {
			return nil, err
		}
		return &ir.DestructuringTarget{Pos: target.Pos, Bindings: bindings}, nil
	default:
		return nil, p.report(p.previous.Position, "Illegal expression on left side of assignment.", fmt.Errorf("invalid assignment target: %T", expr))
	}
}

func (p *Parser) lowerCollectionAssignmentTarget(expr ir.Expr) (ir.CollectionTarget, error) {
	switch expr.(type) {
	case *ir.IdentifierExpr, *ir.PropertyExpr, *ir.IndexExpr:
		target, err := p.lowerAssignmentTarget(expr)
		if err != nil || target == nil {
			return nil, err
		}
		return target.(ir.CollectionTarget), nil
	default:
		return nil, p.report(p.previous.Position, "Illegal expression on left side of assignment.", fmt.Errorf("invalid collection assignment target: %T", expr))
	}
}

func systemObjectLiteral(pos ir.Position) *ir.LiteralExpr {
	return &ir.LiteralExpr{Pos: pos, Kind: ir.LiteralObj, ObjID: 0}
}

// parseLiteralExpr parses a MOO literal into its semantic payload.
// wrapInt64Literal reduces a decimal integer literal modulo 2^64
// and reinterprets the low 64 bits as a signed two's-complement int64, matching
// how MOO's C lexer handles out-of-range literals. Since 10^64 is divisible by
// 2^64, digits before the final 64 cannot affect the result. Integer tokens are
// non-negative (unary minus is parsed separately), while object tokens can
// include a leading sign. The lexer has already validated the token's digits.
func wrapInt64Literal(s string) int64 {
	start := 0
	negative := false
	if s[0] == '+' || s[0] == '-' {
		start = 1
		negative = s[0] == '-'
	}
	if len(s)-start > 64 {
		start = len(s) - 64
	}

	var value uint64
	for i := start; i < len(s); i++ {
		value = value*10 + uint64(s[i]-'0')
	}
	if negative {
		value = 0 - value
	}
	return int64(value)
}

func (p *Parser) parseLiteralExpr() (*ir.LiteralExpr, error) {
	pos := p.current.Position

	switch p.current.Type {
	case TOKEN_INT:
		val, err := strconv.ParseInt(p.current.Value, 10, 64)
		if err != nil {
			// An out-of-range integer literal is not a compile error: MOO's
			// lexer reduces it modulo 2^64 and reinterprets the low 64 bits as
			// a two's-complement signed value (matching ToastStunt's C lexer).
			// This is how the most-negative literal -9223372036854775808 works:
			// the positive token 9223372036854775808 (= 2^63) wraps to INT_MIN.
			if numErr, ok := err.(*strconv.NumError); ok && numErr.Err == strconv.ErrRange {
				val = wrapInt64Literal(p.current.Value)
			} else {
				return nil, fmt.Errorf("failed to parse integer: %w", err)
			}
		}
		p.nextToken()
		return &ir.LiteralExpr{Pos: pos, Kind: ir.LiteralInt, IntValue: val}, nil

	case TOKEN_FLOAT:
		val, err := strconv.ParseFloat(p.current.Value, 64)
		if err != nil {
			if numError, ok := err.(*strconv.NumError); ok && numError.Err == strconv.ErrRange {
				if diagnostic := p.report(pos, "Floating-point literal out of range", err); diagnostic != nil {
					return nil, diagnostic
				}
				val = 0
			} else {
				return nil, fmt.Errorf("failed to parse float: %w", err)
			}
		}
		p.nextToken()
		return &ir.LiteralExpr{Pos: pos, Kind: ir.LiteralFloat, FloatValue: val}, nil

	case TOKEN_STRING:
		val := p.current.Literal
		p.nextToken()
		return &ir.LiteralExpr{Pos: pos, Kind: ir.LiteralString, StringValue: val}, nil

	case TOKEN_ERROR_LIT:
		name := p.current.Value
		if !isErrorName(name) {
			return nil, fmt.Errorf("unknown error code: %s", name)
		}
		p.nextToken()
		return &ir.LiteralExpr{Pos: pos, Kind: ir.LiteralErr, ErrorName: name}, nil

	case TOKEN_OBJECT:
		val := strings.TrimPrefix(p.current.Value, "#")
		id, err := strconv.ParseInt(val, 10, 64)
		if err != nil {
			if numErr, ok := err.(*strconv.NumError); ok && numErr.Err == strconv.ErrRange {
				id = wrapInt64Literal(val)
			} else {
				return nil, fmt.Errorf("failed to parse object ID: %w", err)
			}
		}
		p.nextToken()
		return &ir.LiteralExpr{Pos: pos, Kind: ir.LiteralObj, ObjID: id}, nil

	default:
		return nil, fmt.Errorf("unexpected token: %s", p.current.Type)
	}
}

// parseArgument parses expr or '@' expr (Toast parser.y ne_arglist).
// Splicing belongs to a list entry, never to an expression operand.
func (p *Parser) parseArgument() (ir.Expr, error) {
	if p.current.Type != TOKEN_AT {
		return p.ParseExpression(PREC_LOWEST)
	}
	pos := p.current.Position
	p.nextToken()
	operand, err := p.ParseExpression(PREC_LOWEST)
	if err != nil {
		return nil, err
	}
	return &ir.SpliceExpr{Pos: pos, Expr: operand}, nil
}

// parseCatchCodes parses the codes of an except arm or catch expression:
// ANY, or a nonempty argument list whose elements may be any expression or
// splice (Toast parser.y `codes: tANY | ne_arglist`).
func (p *Parser) parseCatchCodes() ([]ir.Expr, bool, error) {
	if p.current.Type == TOKEN_ANY {
		p.nextToken()
		return nil, true, nil
	}

	var codes []ir.Expr
	for {
		code, err := p.parseArgument()
		if err != nil {
			return nil, false, err
		}
		codes = append(codes, code)
		if p.current.Type != TOKEN_COMMA {
			return codes, false, nil
		}
		p.nextToken() // skip comma
	}
}

// parseListExpr parses a list expression: {expr, expr, ...}.
// It allows full expressions including splice (@).
func (p *Parser) parseListExpr() (ir.Expr, error) {
	pos := p.current.Position
	p.nextToken() // skip '{'

	var elements []ir.Expr

	// Check for empty list
	if p.current.Type == TOKEN_RBRACE {
		p.nextToken() // skip '}'
		return &ir.ListExpr{Pos: pos, Elements: elements}, nil
	}

	// Parse first element
	elem, err := p.parseArgument()
	if err != nil {
		return nil, err
	}

	elements = append(elements, elem)

	// Parse remaining elements
	for p.current.Type == TOKEN_COMMA {
		p.nextToken() // skip ','

		// MOO's grammar has no trailing comma: `{1,}` is a syntax error.
		if p.current.Type == TOKEN_RBRACE {
			return nil, fmt.Errorf("unexpected '}' after ',' in list expression")
		}

		elem, err := p.parseArgument()
		if err != nil {
			return nil, err
		}
		elements = append(elements, elem)
	}

	// Expect closing '}'
	if p.current.Type != TOKEN_RBRACE {
		return nil, fmt.Errorf("expected '}' in list expression, got %s", p.current.Type)
	}
	p.nextToken() // skip '}'

	return &ir.ListExpr{Pos: pos, Elements: elements}, nil
}

// parseMapExpr parses a map expression: [key -> value, ...].
// It allows full expressions.
func (p *Parser) parseMapExpr() (*ir.MapExpr, error) {
	pos := p.current.Position
	p.nextToken() // skip '['

	var pairs []ir.MapPair

	// Check for empty map
	if p.current.Type == TOKEN_RBRACKET {
		p.nextToken() // skip ']'
		return &ir.MapExpr{Pos: pos, Pairs: pairs}, nil
	}

	// Parse first pair
	key, err := p.ParseExpression(PREC_LOWEST)
	if err != nil {
		return nil, err
	}

	if p.current.Type != TOKEN_ARROW {
		return nil, fmt.Errorf("expected '->' in map expression, got %s", p.current.Type)
	}
	p.nextToken() // skip '->'

	value, err := p.ParseExpression(PREC_LOWEST)
	if err != nil {
		return nil, err
	}
	pairs = append(pairs, ir.MapPair{Key: key, Value: value})

	// Parse remaining pairs
	for p.current.Type == TOKEN_COMMA {
		p.nextToken() // skip ','

		// MOO's grammar has no trailing comma: `[1 -> 2,]` is a syntax error.
		if p.current.Type == TOKEN_RBRACKET {
			return nil, fmt.Errorf("unexpected ']' after ',' in map expression")
		}

		key, err := p.ParseExpression(PREC_LOWEST)
		if err != nil {
			return nil, err
		}

		if p.current.Type != TOKEN_ARROW {
			return nil, fmt.Errorf("expected '->' in map expression, got %s", p.current.Type)
		}
		p.nextToken() // skip '->'

		value, err := p.ParseExpression(PREC_LOWEST)
		if err != nil {
			return nil, err
		}
		pairs = append(pairs, ir.MapPair{Key: key, Value: value})
	}

	// Expect closing ']'
	if p.current.Type != TOKEN_RBRACKET {
		return nil, fmt.Errorf("expected ']' in map expression, got %s", p.current.Type)
	}
	p.nextToken() // skip ']'

	return &ir.MapExpr{Pos: pos, Pairs: pairs}, nil
}
