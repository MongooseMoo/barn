package parser

import (
	"fmt"

	"github.com/MongooseMoo/barn/ir"
)

// parseStatement parses a single statement
func (p *Parser) parseStatement() (ir.Stmt, error) {
	// Only enclosing block constructs consume statement depth. Terminal
	// statements and sibling statements do not accumulate the budget.
	switch p.current.Type {
	case TOKEN_IF, TOKEN_WHILE, TOKEN_FOR, TOKEN_FORK, TOKEN_TRY:
		if p.syntaxDepth >= MaxNestingDepth {
			return nil, p.limitError()
		}
		p.syntaxDepth++
		defer func() { p.syntaxDepth-- }()
	}
	switch p.current.Type {
	case TOKEN_IF:
		return p.parseIfStatement()
	case TOKEN_WHILE:
		return p.parseWhileStatement()
	case TOKEN_FOR:
		return p.parseForStatement()
	case TOKEN_FORK:
		return p.parseForkStatement()
	case TOKEN_TRY:
		return p.parseTryStatement()
	case TOKEN_RETURN:
		return p.parseReturnStatement()
	case TOKEN_BREAK:
		return p.parseBreakStatement()
	case TOKEN_CONTINUE:
		return p.parseContinueStatement()
	case TOKEN_LBRACE:
		// Could be scatter assignment or list expression
		return p.parseExpressionStatement()
	case TOKEN_SEMICOLON:
		// Empty statement
		pos := p.current.Position
		p.nextToken()
		return &ir.EmptyStmt{Pos: pos}, nil
	default:
		// Expression statement
		return p.parseExpressionStatement()
	}
}

// parseIfStatement parses if/elseif/else/endif
func (p *Parser) parseIfStatement() (ir.Stmt, error) {
	pos := p.current.Position
	p.nextToken() // consume 'if'

	// Parse condition
	if p.current.Type != TOKEN_LPAREN {
		return nil, fmt.Errorf("expected '(' after 'if'")
	}
	p.nextToken() // consume '('

	condition, err := p.ParseExpression(PREC_LOWEST)
	if err != nil {
		return nil, err
	}

	if p.current.Type != TOKEN_RPAREN {
		return nil, fmt.Errorf("expected ')' after if condition")
	}
	p.nextToken() // consume ')'

	// Parse body
	body, err := p.parseBody(TOKEN_ELSEIF, TOKEN_ELSE, TOKEN_ENDIF)
	if err != nil {
		return nil, err
	}

	conditions := []ir.Expr{condition}
	bodies := [][]ir.Stmt{body}
	positions := []ir.Position{pos}

	// Parse concrete elseif clauses for direct lowering to nested conditionals.
	for p.current.Type == TOKEN_ELSEIF {
		elseIfPos := p.current.Position
		p.nextToken() // consume 'elseif'

		if p.current.Type != TOKEN_LPAREN {
			return nil, fmt.Errorf("expected '(' after 'elseif'")
		}
		p.nextToken()

		elseIfCond, err := p.ParseExpression(PREC_LOWEST)
		if err != nil {
			return nil, err
		}

		if p.current.Type != TOKEN_RPAREN {
			return nil, fmt.Errorf("expected ')' after elseif condition")
		}
		p.nextToken()

		elseIfBody, err := p.parseBody(TOKEN_ELSEIF, TOKEN_ELSE, TOKEN_ENDIF)
		if err != nil {
			return nil, err
		}

		conditions = append(conditions, elseIfCond)
		bodies = append(bodies, elseIfBody)
		positions = append(positions, elseIfPos)
	}

	// Parse else clause (optional)
	var elseBody []ir.Stmt
	if p.current.Type == TOKEN_ELSE {
		p.nextToken() // consume 'else'
		elseBody, err = p.parseBody(TOKEN_ENDIF)
		if err != nil {
			return nil, err
		}
	}

	// Expect endif
	if p.current.Type != TOKEN_ENDIF {
		return nil, fmt.Errorf("expected 'endif'")
	}
	p.nextToken() // consume 'endif'

	for i := len(conditions) - 1; i > 0; i-- {
		elseBody = []ir.Stmt{&ir.IfStmt{
			Pos:       positions[i],
			Condition: conditions[i],
			Body:      bodies[i],
			Else:      elseBody,
		}}
	}

	return &ir.IfStmt{Pos: pos, Condition: condition, Body: body, Else: elseBody}, nil
}

// parseWhileStatement parses while loops
func (p *Parser) parseWhileStatement() (ir.Stmt, error) {
	pos := p.current.Position
	p.nextToken() // consume 'while'

	// Check for optional label
	var label string
	if p.current.Type == TOKEN_IDENTIFIER && p.peek.Type == TOKEN_LPAREN {
		label = p.current.Value
		p.nextToken() // consume label
	}

	// Parse condition
	if p.current.Type != TOKEN_LPAREN {
		return nil, fmt.Errorf("expected '(' in while statement")
	}
	p.nextToken() // consume '('

	condition, err := p.ParseExpression(PREC_LOWEST)
	if err != nil {
		return nil, err
	}

	if p.current.Type != TOKEN_RPAREN {
		return nil, fmt.Errorf("expected ')' after while condition")
	}
	p.nextToken() // consume ')'

	loopDepth := len(p.sourceLoops)
	p.sourceLoops = append(p.sourceLoops, sourceLoop{names: []string{label}})
	defer func() { p.sourceLoops = p.sourceLoops[:loopDepth] }()
	// Parse body
	body, err := p.parseBody(TOKEN_ENDWHILE)
	if err != nil {
		return nil, err
	}

	// Expect endwhile
	if p.current.Type != TOKEN_ENDWHILE {
		return nil, fmt.Errorf("expected 'endwhile'")
	}
	p.nextToken() // consume 'endwhile'

	return &ir.WhileStmt{
		Pos:       pos,
		Label:     label,
		Condition: condition,
		Body:      body,
	}, nil
}

// parseForStatement parses for loops (list, range, or map iteration)
func (p *Parser) parseForStatement() (ir.Stmt, error) {
	startPos := p.current.Position
	p.nextToken() // consume 'for'

	// Parse variable name(s). A for loop has no label (Toast parser.y
	// accepts only "for ID in", "for ID, ID in"); its exit names are its
	// variables.
	if p.current.Type != TOKEN_IDENTIFIER {
		return nil, fmt.Errorf("expected identifier in for loop")
	}
	value := p.current.Value
	p.nextToken()

	var index string
	if p.current.Type == TOKEN_COMMA {
		p.nextToken() // consume comma
		if p.current.Type != TOKEN_IDENTIFIER {
			return nil, fmt.Errorf("expected identifier after comma in for loop")
		}
		index = p.current.Value
		p.nextToken()
	}

	// Expect 'in'
	if p.current.Type != TOKEN_IN {
		return nil, fmt.Errorf("expected 'in' in for loop")
	}
	p.nextToken() // consume 'in'

	// Check for range [start..end] or container (expr)
	var container ir.Expr
	var rangeStart, rangeEnd ir.Expr
	var err error

	switch p.current.Type {
	case TOKEN_LBRACKET:
		// Range iteration: for x in [start..end]
		if index != "" {
			return nil, fmt.Errorf("range loop cannot bind an index variable")
		}
		p.nextToken() // consume '['

		rangeStart, err = p.ParseExpression(PREC_LOWEST)
		if err != nil {
			return nil, err
		}

		if p.current.Type != TOKEN_RANGE {
			return nil, fmt.Errorf("expected '..' in range expression")
		}
		p.nextToken() // consume '..'

		rangeEnd, err = p.ParseExpression(PREC_LOWEST)
		if err != nil {
			return nil, err
		}

		if p.current.Type != TOKEN_RBRACKET {
			return nil, fmt.Errorf("expected ']' after range expression")
		}
		p.nextToken() // consume ']'

	case TOKEN_LPAREN:
		// List/map iteration: for x in (expr)
		p.nextToken() // consume '('

		container, err = p.ParseExpression(PREC_LOWEST)
		if err != nil {
			return nil, err
		}

		if p.current.Type != TOKEN_RPAREN {
			return nil, fmt.Errorf("expected ')' after for loop expression")
		}
		p.nextToken() // consume ')'
	case TOKEN_LBRACE:
		// List literal iteration: for x in {expr, ...} or {start..end}
		// Parse the list/map expression directly
		container, err = p.ParseExpression(PREC_LOWEST)
		if err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("expected '[' or '(' after 'in' in for loop")
	}

	loopDepth := len(p.sourceLoops)
	p.sourceLoops = append(p.sourceLoops, sourceLoop{names: []string{value, index}})
	defer func() { p.sourceLoops = p.sourceLoops[:loopDepth] }()
	// Parse body
	body, err := p.parseBody(TOKEN_ENDFOR)
	if err != nil {
		return nil, err
	}

	// Expect endfor
	if p.current.Type != TOKEN_ENDFOR {
		return nil, fmt.Errorf("expected 'endfor'")
	}
	p.nextToken() // consume 'endfor'

	if container != nil {
		return &ir.CollectionLoopStmt{
			Pos:        startPos,
			Value:      value,
			Index:      index,
			Collection: container,
			Body:       body,
		}, nil
	}

	return &ir.RangeLoopStmt{
		Pos:   startPos,
		Value: value,
		Start: rangeStart,
		End:   rangeEnd,
		Body:  body,
	}, nil
}

// parseForkStatement parses fork statements
// Syntax: fork [varname] (delay) body endfork
func (p *Parser) parseForkStatement() (ir.Stmt, error) {
	pos := p.current.Position
	p.nextToken() // consume 'fork'

	// Check for optional variable name
	var varName string
	if p.current.Type == TOKEN_IDENTIFIER && p.peek.Type == TOKEN_LPAREN {
		varName = p.current.Value
		p.nextToken() // consume variable name
	}

	// Parse delay expression in parentheses
	if p.current.Type != TOKEN_LPAREN {
		return nil, fmt.Errorf("expected '(' after 'fork'")
	}
	p.nextToken() // consume '('

	delay, err := p.ParseExpression(PREC_LOWEST)
	if err != nil {
		return nil, err
	}

	if p.current.Type != TOKEN_RPAREN {
		return nil, fmt.Errorf("expected ')' after fork delay")
	}
	p.nextToken() // consume ')'

	outerLoops := p.sourceLoops
	p.sourceLoops = nil // A fork body cannot exit loops in its parent task.
	defer func() { p.sourceLoops = outerLoops }()
	// Parse fork body
	body, err := p.parseBody(TOKEN_ENDFORK)
	if err != nil {
		return nil, err
	}

	// Expect endfork
	if p.current.Type != TOKEN_ENDFORK {
		return nil, fmt.Errorf("expected 'endfork'")
	}
	p.nextToken() // consume 'endfork'

	return &ir.ForkStmt{
		Pos:     pos,
		Delay:   delay,
		VarName: varName,
		Body:    body,
	}, nil
}

// parseReturnStatement parses return statements
func (p *Parser) parseReturnStatement() (ir.Stmt, error) {
	pos := p.current.Position
	p.nextToken() // consume 'return'

	var value ir.Expr
	var err error

	// Check if there's an expression to return
	if p.current.Type != TOKEN_SEMICOLON && p.current.Type != TOKEN_EOF {
		value, err = p.ParseExpression(PREC_LOWEST)
		if err != nil {
			return nil, err
		}
	}

	// Expect semicolon
	if p.current.Type != TOKEN_SEMICOLON {
		return nil, fmt.Errorf("expected ';' after return statement")
	}
	p.nextToken() // consume ';'

	return &ir.ReturnStmt{
		Pos:   pos,
		Value: value,
	}, nil
}

// parseBreakStatement parses break statements.
// Syntax: break; OR break ID; where ID names an enclosing loop.
// Mirrors parseContinueStatement (ToastStunt parser.y:241-252).
func (p *Parser) parseBreakStatement() (ir.Stmt, error) {
	pos := p.current.Position
	p.nextToken() // consume 'break'

	var label string
	if p.current.Type == TOKEN_IDENTIFIER {
		label = p.current.Value
		p.nextToken()
	}

	// Expect semicolon
	if p.current.Type != TOKEN_SEMICOLON {
		return nil, fmt.Errorf("expected ';' after break statement")
	}
	if err := p.checkLoopExit(p.current.Position, label, "break"); err != nil {
		return nil, err
	}
	p.nextToken() // consume ';'

	return &ir.BreakStmt{
		Pos:   pos,
		Label: label,
	}, nil
}

// parseContinueStatement parses continue statements
func (p *Parser) parseContinueStatement() (ir.Stmt, error) {
	pos := p.current.Position
	p.nextToken() // consume 'continue'

	var label string
	if p.current.Type == TOKEN_IDENTIFIER {
		label = p.current.Value
		p.nextToken()
	}

	// Expect semicolon
	if p.current.Type != TOKEN_SEMICOLON {
		return nil, fmt.Errorf("expected ';' after continue statement")
	}
	if err := p.checkLoopExit(p.current.Position, label, "continue"); err != nil {
		return nil, err
	}
	p.nextToken() // consume ';'

	return &ir.ContinueStmt{
		Pos:   pos,
		Label: label,
	}, nil
}

// parseExpressionStatement parses an expression statement
func (p *Parser) parseExpressionStatement() (ir.Stmt, error) {
	pos := p.current.Position

	expr, err := p.ParseExpression(PREC_LOWEST)
	if err != nil {
		return nil, err
	}

	// Expect semicolon
	if p.current.Type != TOKEN_SEMICOLON {
		return nil, fmt.Errorf("expected ';' after expression statement")
	}
	p.nextToken() // consume ';'

	return &ir.ExprStmt{
		Pos:  pos,
		Expr: expr,
	}, nil
}

// parseBody parses a sequence of statements until one of the terminators is reached
func (p *Parser) parseBody(terminators ...TokenType) ([]ir.Stmt, error) {
	var body []ir.Stmt

	for {
		// Check if we've reached a terminator
		isTerminator := false
		for _, term := range terminators {
			if p.current.Type == term {
				isTerminator = true
				break
			}
		}
		if isTerminator || p.current.Type == TOKEN_EOF {
			break
		}

		stmt, err := p.parseStatement()
		if err != nil {
			return nil, err
		}
		body = append(body, stmt)
	}

	return body, nil
}

// parseTryStatement parses try/except/finally/endtry statements
// Handles the two forms Toast accepts:
// - try ... except ... endtry
// - try ... finally ... endtry
func (p *Parser) parseTryStatement() (ir.Stmt, error) {
	pos := p.current.Position
	p.nextToken() // consume 'try'

	// Parse try body
	body, err := p.parseBody(TOKEN_EXCEPT, TOKEN_FINALLY, TOKEN_ENDTRY)
	if err != nil {
		return nil, err
	}

	var handlers []ir.ExceptionHandler
	var finalizer *ir.Finalizer

	// Parse except clauses (zero or more)
	for p.current.Type == TOKEN_EXCEPT {
		exceptPos := p.current.Position
		if len(handlers) > 0 && handlers[len(handlers)-1].IsAny {
			if err := p.report(exceptPos, "Unreachable EXCEPT clause", nil); err != nil {
				return nil, err
			}
		} else if len(handlers) > 255 {
			// Toast counts the arms already listed (parser.y), so 256 arms
			// compile and the 257th is refused.
			if err := p.report(exceptPos, "Too many EXCEPT clauses (max. 255)", nil); err != nil {
				return nil, err
			}
		}
		p.nextToken() // consume 'except'

		// Optional variable to bind the error
		var variable string
		if p.current.Type == TOKEN_IDENTIFIER {
			variable = p.current.Value
			p.nextToken()
		}

		// Parse error codes in parentheses
		if p.current.Type != TOKEN_LPAREN {
			return nil, fmt.Errorf("expected '(' after 'except'")
		}
		p.nextToken() // consume '('

		codes, isAny, err := p.parseCatchCodes()
		if err != nil {
			return nil, err
		}

		if p.current.Type != TOKEN_RPAREN {
			return nil, fmt.Errorf("expected ')' after error codes")
		}
		p.nextToken() // consume ')'

		// Parse except body
		exceptBody, err := p.parseBody(TOKEN_EXCEPT, TOKEN_FINALLY, TOKEN_ENDTRY)
		if err != nil {
			return nil, err
		}

		handlers = append(handlers, ir.ExceptionHandler{
			Pos:      exceptPos,
			Variable: variable,
			Codes:    codes,
			IsAny:    isAny,
			Body:     exceptBody,
		})
	}

	// Parse finally clause. Toast's grammar (parser.y:277-288) has only
	// `try statements excepts endtry` and `try statements finally statements
	// endtry`, so a finally after an except clause is a syntax error.
	if p.current.Type == TOKEN_FINALLY && len(handlers) > 0 {
		return nil, fmt.Errorf("expected 'endtry' or 'except', got 'finally'")
	}
	if p.current.Type == TOKEN_FINALLY {
		finalizerPos := p.current.Position
		p.nextToken() // consume 'finally'

		finalizerBody, err := p.parseBody(TOKEN_ENDTRY)
		if err != nil {
			return nil, err
		}
		finalizer = &ir.Finalizer{Pos: finalizerPos, Body: finalizerBody}
	}

	// Consume 'endtry'
	if p.current.Type != TOKEN_ENDTRY {
		return nil, fmt.Errorf("expected 'endtry'")
	}
	p.nextToken() // consume 'endtry'

	if len(handlers) == 0 && finalizer == nil {
		return nil, fmt.Errorf("try statement must have except or finally clause")
	}

	return &ir.TryStmt{Pos: pos, Body: body, Handlers: handlers, Finalizer: finalizer}, nil
}

type braceLookahead struct {
	offset    int
	depth     int
	itemStart bool
	optional  bool
}

// optionalScatterAhead reports whether the leading '{' begins the dedicated
// scatter production with an optional ('?') item.
//
// A '{...}' is fundamentally a list literal; it is a scatter target ONLY when a
// top-level '=' immediately follows the matching '}'. This mirrors ToastStunt's
// grammar (src/parser.y): a brace-group reduces to a list expr via
//
//	expr: '{' arglist '}'                          (parser.y:630)
//
// and only becomes a scatter assignment when an '=' follows, either by
// reinterpreting a list LHS
//
//	expr: expr '=' expr   // if LHS is EXPR_LIST -> EXPR_SCATTER   (parser.y:466-487)
//
// or via the dedicated optional/rest production
//
//	expr: '{' scatter '}' '=' expr                 (parser.y:488-495)
//
// The LALR parser distinguishes the two with one token of lookahead on '='.
// A speculative scan records this decision for every nested brace along the
// way. The real lexer is left alone so diagnostics still see errors in order.
//
// Only the dedicated production's 'scatter' requires an optional item; without
// one the target is a list literal lowered by expr '=' expr, which binds with
// assignment precedence.
//
// p.current is the opening '{'; p.peek is the first token inside it.
func (p *Parser) optionalScatterAhead() bool {
	if offset := p.current.Position.Offset; offset < p.scannedBracesEnd {
		_, optional := p.optionalScatters[offset]
		delete(p.optionalScatters, offset)
		return optional
	}

	lex := *p.lexer
	depth := 1
	braces := make([]braceLookahead, 1, 16)
	braces[0] = braceLookahead{depth: 1, itemStart: true}
	for tok := p.peek; ; tok = lex.NextToken() {
		group := &braces[len(braces)-1]
		if depth == group.depth && group.itemStart && tok.Type == TOKEN_QUESTION {
			group.optional = true
		}
		group.itemStart = depth == group.depth && tok.Type == TOKEN_COMMA
		switch tok.Type {
		case TOKEN_LBRACE, TOKEN_LBRACKET, TOKEN_LPAREN:
			depth++
			// Deeper brace prefixes exceed the parser's own nesting limit.
			if tok.Type == TOKEN_LBRACE && len(braces) < MaxNestingDepth {
				braces = append(braces, braceLookahead{offset: tok.Position.Offset, depth: depth, itemStart: true})
			}
		case TOKEN_RBRACE, TOKEN_RBRACKET, TOKEN_RPAREN:
			if depth == group.depth {
				if len(braces) == 1 {
					p.scannedBracesEnd = tok.Position.Offset
					return group.optional && lex.NextToken().Type == TOKEN_ASSIGN
				}
				if group.optional {
					probe := lex
					if probe.NextToken().Type == TOKEN_ASSIGN {
						if p.optionalScatters == nil {
							p.optionalScatters = make(map[int]struct{})
						}
						p.optionalScatters[group.offset] = struct{}{}
					}
				}
				braces = braces[:len(braces)-1]
			}
			depth--
		case TOKEN_EOF:
			p.scannedBracesEnd = tok.Position.Offset
			return false
		}
	}
}

// parseScatterAssign parses '{' scatter '}' '=' expr, the scatter production
// that admits optional and rest targets. It is an expression in Toast's
// grammar, so statements and expression prefixes share it.
func (p *Parser) parseScatterAssign(valuePrec int) (*ir.AssignExpr, error) {
	pos := p.current.Position
	p.nextToken() // consume '{'

	var bindings []ir.Binding
	var prefix []ir.Expr
	optionalSeen := false

	for p.current.Type != TOKEN_RBRACE && p.current.Type != TOKEN_EOF {
		if !optionalSeen && p.current.Type != TOKEN_QUESTION {
			element, err := p.parseArgument()
			if err != nil {
				return nil, err
			}
			prefix = append(prefix, element)
		} else {
			binding, err := p.parseScatterBinding()
			if err != nil {
				return nil, err
			}
			if !optionalSeen {
				optionalSeen = true
				bindings, err = p.scatterBindings(prefix)
				if err != nil {
					return nil, err
				}
			}
			bindings = append(bindings, binding)
		}

		if p.current.Type == TOKEN_COMMA {
			p.nextToken() // consume ','
			if p.current.Type == TOKEN_RBRACE {
				return nil, fmt.Errorf("unexpected '}' after ',' in scatter")
			}
		} else if p.current.Type != TOKEN_RBRACE {
			return nil, fmt.Errorf("expected ',' or '}' in scatter")
		}
	}

	if p.current.Type != TOKEN_RBRACE {
		return nil, fmt.Errorf("expected '}' after scatter targets")
	}
	p.nextToken() // consume '}'

	// Must be followed by =
	if p.current.Type != TOKEN_ASSIGN {
		return nil, fmt.Errorf("scatter must be followed by '='")
	}
	p.nextToken() // consume '='

	// Parse value expression
	value, err := p.ParseExpression(valuePrec)
	if err != nil {
		return nil, err
	}

	if err := p.validateScatterBindings(bindings); err != nil {
		return nil, err
	}

	return &ir.AssignExpr{
		Pos:    pos,
		Target: &ir.DestructuringTarget{Pos: pos, Bindings: bindings},
		Value:  value,
	}, nil
}

// parseScatterBinding parses a single binding: var, ?var, ?var = default, @var.
func (p *Parser) parseScatterBinding() (ir.Binding, error) {
	pos := p.current.Position

	optional := false
	rest := false
	switch p.current.Type {
	case TOKEN_QUESTION:
		optional = true
		p.nextToken() // consume '?'
	case TOKEN_AT:
		rest = true
		p.nextToken() // consume '@'
	}

	// Parse identifier
	if p.current.Type != TOKEN_IDENTIFIER {
		return nil, fmt.Errorf("expected identifier in scatter target")
	}
	name := p.current.Value
	p.nextToken()

	if optional {
		var defaultExpr ir.Expr
		if p.current.Type == TOKEN_ASSIGN {
			p.nextToken() // consume '='
			var err error
			defaultExpr, err = p.ParseExpression(PREC_LOWEST)
			if err != nil {
				return nil, err
			}
		}
		return &ir.OptionalBinding{Pos: pos, Name: name, Default: defaultExpr}, nil
	}
	if rest {
		return &ir.RestBinding{Pos: pos, Name: name}, nil
	}

	return &ir.RequiredBinding{Pos: pos, Name: name}, nil
}
