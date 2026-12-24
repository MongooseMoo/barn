package parser

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/MongooseMoo/barn/internal/floattext"
	"github.com/MongooseMoo/barn/internal/moonames"
	"github.com/MongooseMoo/barn/ir"
)

// Non-binary precedence aliases. Binary precedence, spelling, and associativity
// all come from binaryOperatorSpecs.
const (
	precedenceLowest   = PREC_LOWEST
	precedenceAssign   = PREC_ASSIGNMENT
	precedenceTernary  = PREC_TERNARY
	precedenceUnary    = PREC_UNARY
	precedenceProperty = PREC_POSTFIX
)

// FormatMOO converts a semantic verb program back to MOO source lines.
// Invalid input returns nil; use FormatMOOChecked to obtain the error.
func FormatMOO(program *ir.Program) []string {
	lines, _ := formatMOOChecked(program, false)
	return lines
}

// FormatMOOFullyParenthesized emits Toast's fully-parenthesized decompile form.
// Invalid input returns nil; use FormatMOOFullyParenthesizedChecked for the error.
func FormatMOOFullyParenthesized(program *ir.Program) []string {
	lines, _ := formatMOOChecked(program, true)
	return lines
}

// FormatMOOChecked validates recursive formatter input before producing output.
// Canonical MOO source cannot contain NUL. Rejection returns nil source lines.
func FormatMOOChecked(program *ir.Program) ([]string, error) {
	return formatMOOChecked(program, false)
}

// FormatMOOFullyParenthesizedChecked returns complete source or an error.
func FormatMOOFullyParenthesizedChecked(program *ir.Program) ([]string, error) {
	return formatMOOChecked(program, true)
}

// FormattingError is a frontend representability failure. No output is returned
// when any nested formatter records one; Unwrap preserves its specific cause.
type FormattingError struct {
	Position ir.Position
	Cause    error
}

func (e *FormattingError) Error() string { return e.Cause.Error() }
func (e *FormattingError) Unwrap() error { return e.Cause }

// FormatOptions are the arguments of Toast's unparser (verb_code's
// fully-paren and indent arguments).
type FormatOptions struct {
	FullyParenthesized bool
	// Unindented leaves out the two spaces per nesting level.
	Unindented bool
	// ElseIfArms are the IfStmts written as `elseif' arms (see ElseIfArms);
	// any other IfStmt alone in an Else prints as `else' and a nested `if'.
	// Nil means the program's source is not known, and every IfStmt alone in
	// an Else prints as an `elseif' arm.
	ElseIfArms map[*ir.IfStmt]bool
	// ToastFloats spells every float literal as Toast's unparser prints it,
	// printf "%.15g", which can lose precision. verb_code() and unparse_ast()
	// display code this way. Without it a float is spelled exactly, so
	// source that is parsed again (stored verb code) keeps its values.
	ToastFloats bool
	// FoldNumericNegation displays negated numbers as Toast literals.
	FoldNumericNegation bool
}

// ElseIfArms returns the IfStmts written as elseif arms. It also recognizes
// the older nested representation by the position of the source keyword.
func ElseIfArms(source string, program *ir.Program) map[*ir.IfStmt]bool {
	arms := make(map[*ir.IfStmt]bool)
	var block func([]ir.Stmt)
	block = func(stmts []ir.Stmt) {
		for _, stmt := range stmts {
			switch s := stmt.(type) {
			case *ir.IfStmt:
				if len(s.Else) == 1 {
					if next, ok := s.Else[0].(*ir.IfStmt); ok {
						at := next.Pos.Offset
						if at >= 0 && at+6 <= len(source) && strings.EqualFold(source[at:at+6], "elseif") {
							arms[next] = true
						}
					}
				}
				block(s.Body)
				for _, arm := range s.ElseIf {
					arms[arm] = true
					block(arm.Body)
				}
				block(s.Else)
			case *ir.WhileStmt:
				block(s.Body)
			case *ir.CollectionLoopStmt:
				block(s.Body)
			case *ir.RangeLoopStmt:
				block(s.Body)
			case *ir.ForkStmt:
				block(s.Body)
			case *ir.TryStmt:
				block(s.Body)
				for _, handler := range s.Handlers {
					block(handler.Body)
				}
				if s.Finalizer != nil {
					block(s.Finalizer.Body)
				}
			}
		}
	}
	block(program.Statements)
	return arms
}

// FormatMOOWith formats a program with the given verb_code() arguments.
func FormatMOOWith(program *ir.Program, options FormatOptions) ([]string, error) {
	if err := ir.Validate(program); err != nil {
		return nil, err
	}
	return formatLines(program, &mooFormatter{options: options})
}

// FormatUncheckedWith formats a program whose producer has already checked
// its shape, without ir.Validate. unparse_ast() uses it: a tree may nest up
// to 1000 levels, deeper than the parser allows, and may hold scatters the
// parser would reject, which Toast's unparser still prints.
func FormatUncheckedWith(program *ir.Program, options FormatOptions) ([]string, error) {
	return formatLines(program, &mooFormatter{options: options})
}

type mooFormatter struct {
	err       error
	options   FormatOptions
	spellings map[string]string
}

func (f *mooFormatter) fail(pos ir.Position, cause error) string {
	if f.err == nil {
		f.err = &FormattingError{Position: pos, Cause: cause}
	}
	return ""
}

func formatMOOChecked(program *ir.Program, fullyParenthesized bool) ([]string, error) {
	return FormatMOOWith(program, FormatOptions{
		FullyParenthesized: fullyParenthesized,
		// The IR already separates explicit elseif arms from nested ifs.
		ElseIfArms: map[*ir.IfStmt]bool{},
	})
}

func formatLines(program *ir.Program, f *mooFormatter) ([]string, error) {
	if len(program.Statements) == 0 {
		return []string{}, nil
	}
	f.spellings = ir.VariableSpellings(program)

	fullyParenthesized := f.options.FullyParenthesized
	var lines []string
	for _, stmt := range program.Statements {
		line := f.stmt(stmt, 0, fullyParenthesized)
		if strings.IndexByte(line, 0) >= 0 {
			return nil, &FormattingError{Position: stmt.Position(), Cause: ErrNULInSource}
		}
		if f.err != nil {
			return nil, f.err
		}
		lines = append(lines, strings.Split(line, "\n")...)
	}
	return lines, nil
}

// stmt converts a statement to source code
func (f *mooFormatter) stmt(stmt ir.Stmt, indent int, fullyParenthesized bool) string {
	indentStr := strings.Repeat("  ", indent)
	if f.options.Unindented {
		indentStr = ""
	}

	switch s := stmt.(type) {
	case *ir.EmptyStmt:
		return indentStr + ";"
	case *ir.ExprStmt:
		return indentStr + f.expr(s.Expr, precedenceLowest, fullyParenthesized) + ";"

	case *ir.ReturnStmt:
		if s.Value == nil {
			return indentStr + "return;"
		}
		return indentStr + "return " + f.expr(s.Value, precedenceLowest, fullyParenthesized) + ";"

	case *ir.IfStmt:
		var sb strings.Builder
		sb.WriteString(indentStr + "if (" + f.expr(s.Condition, precedenceLowest, fullyParenthesized) + ")\n")
		writeBody := func(body []ir.Stmt) {
			for _, bodyStmt := range body {
				sb.WriteString(f.stmt(bodyStmt, indent+1, fullyParenthesized) + "\n")
			}
		}
		writeArm := func(arm *ir.IfStmt) {
			sb.WriteString(indentStr + "elseif (" + f.expr(arm.Condition, precedenceLowest, fullyParenthesized) + ")\n")
			writeBody(arm.Body)
		}
		writeBody(s.Body)
		for _, arm := range s.ElseIf {
			writeArm(arm)
		}
		otherwise := s.Else
		for {
			if len(otherwise) == 1 {
				if next, ok := otherwise[0].(*ir.IfStmt); ok && (f.options.ElseIfArms == nil || f.options.ElseIfArms[next]) {
					writeArm(next)
					for _, arm := range next.ElseIf {
						writeArm(arm)
					}
					otherwise = next.Else
					continue
				}
			}
			if len(otherwise) > 0 {
				sb.WriteString(indentStr + "else\n")
				writeBody(otherwise)
			}
			break
		}
		sb.WriteString(indentStr + "endif")
		return strings.TrimSuffix(sb.String(), "\n")

	case *ir.WhileStmt:
		var sb strings.Builder
		if s.Label != "" {
			sb.WriteString(indentStr + "while " + f.varName(s.Pos, s.Label) + " (" + f.expr(s.Condition, precedenceLowest, fullyParenthesized) + ")\n")
		} else {
			sb.WriteString(indentStr + "while (" + f.expr(s.Condition, precedenceLowest, fullyParenthesized) + ")\n")
		}
		for _, bodyStmt := range s.Body {
			sb.WriteString(f.stmt(bodyStmt, indent+1, fullyParenthesized) + "\n")
		}
		sb.WriteString(indentStr + "endwhile")
		return strings.TrimSuffix(sb.String(), "\n")

	case *ir.CollectionLoopStmt:
		var sb strings.Builder
		sb.WriteString(indentStr + "for ")
		if s.Label != "" {
			sb.WriteString(f.varName(s.Pos, s.Label) + " ")
		}
		if s.Index != "" {
			sb.WriteString(f.varName(s.Pos, s.Value) + ", " + f.varName(s.Pos, s.Index) + " in (" + f.expr(s.Collection, precedenceLowest, fullyParenthesized) + ")\n")
		} else {
			sb.WriteString(f.varName(s.Pos, s.Value) + " in (" + f.expr(s.Collection, precedenceLowest, fullyParenthesized) + ")\n")
		}
		for _, bodyStmt := range s.Body {
			sb.WriteString(f.stmt(bodyStmt, indent+1, fullyParenthesized) + "\n")
		}
		sb.WriteString(indentStr + "endfor")
		return strings.TrimSuffix(sb.String(), "\n")

	case *ir.RangeLoopStmt:
		var sb strings.Builder
		sb.WriteString(indentStr + "for ")
		if s.Label != "" {
			sb.WriteString(f.varName(s.Pos, s.Label) + " ")
		}
		sb.WriteString(f.varName(s.Pos, s.Value) + " in [" + f.expr(s.Start, precedenceLowest, fullyParenthesized) + ".." + f.expr(s.End, precedenceLowest, fullyParenthesized) + "]\n")
		for _, bodyStmt := range s.Body {
			sb.WriteString(f.stmt(bodyStmt, indent+1, fullyParenthesized) + "\n")
		}
		sb.WriteString(indentStr + "endfor")
		return strings.TrimSuffix(sb.String(), "\n")

	case *ir.BreakStmt:
		if s.Label != "" {
			return indentStr + "break " + f.varName(s.Pos, s.Label) + ";"
		}
		return indentStr + "break;"

	case *ir.ContinueStmt:
		if s.Label != "" {
			return indentStr + "continue " + f.varName(s.Pos, s.Label) + ";"
		}
		return indentStr + "continue;"

	case *ir.TryStmt:
		var sb strings.Builder
		sb.WriteString(indentStr + "try\n")
		for _, bodyStmt := range s.Body {
			sb.WriteString(f.stmt(bodyStmt, indent+1, fullyParenthesized) + "\n")
		}
		for _, handler := range s.Handlers {
			sb.WriteString(indentStr + "except ")
			if handler.Variable != "" {
				sb.WriteString(f.varName(handler.Pos, handler.Variable) + " ")
			}
			sb.WriteString("(")
			sb.WriteString(f.codes(handler.IsAny, handler.Codes, fullyParenthesized))
			sb.WriteString(")\n")
			for _, bodyStmt := range handler.Body {
				sb.WriteString(f.stmt(bodyStmt, indent+1, fullyParenthesized) + "\n")
			}
		}
		if s.Finalizer != nil {
			sb.WriteString(indentStr + "finally\n")
			for _, bodyStmt := range s.Finalizer.Body {
				sb.WriteString(f.stmt(bodyStmt, indent+1, fullyParenthesized) + "\n")
			}
		}
		sb.WriteString(indentStr + "endtry")
		return strings.TrimSuffix(sb.String(), "\n")

	case *ir.ForkStmt:
		var sb strings.Builder
		sb.WriteString(indentStr + "fork ")
		if s.VarName != "" {
			sb.WriteString(f.varName(s.Pos, s.VarName) + " ")
		}
		sb.WriteString("(" + f.expr(s.Delay, precedenceLowest, fullyParenthesized) + ")\n")
		for _, bodyStmt := range s.Body {
			sb.WriteString(f.stmt(bodyStmt, indent+1, fullyParenthesized) + "\n")
		}
		sb.WriteString(indentStr + "endfork")
		return strings.TrimSuffix(sb.String(), "\n")

	default:
		return f.fail(ir.Position{}, fmt.Errorf("unsupported statement %T", stmt))
	}
}

// expr converts an expression to source code
func (f *mooFormatter) expr(expr ir.Expr, parentPrecedence int, fullyParenthesized bool) string {
	switch e := expr.(type) {
	case *ir.LiteralExpr:
		// Toast writes an integer base bare; property() separates it from a
		// following dot so it does not lex as a float.
		return f.literal(e)

	case *ir.IdentifierExpr:
		return f.varName(e.Pos, e.Name)

	case *ir.UnaryExpr:
		if f.options.FoldNumericNegation {
			if literal, ok := ir.NumericLiteral(e); ok {
				var result string
				if literal.Kind == ir.LiteralInt {
					result = strconv.FormatInt(literal.IntValue, 10)
				} else {
					result = f.literal(&literal)
				}
				if parentPrecedence > precedenceUnary && strings.HasPrefix(result, "-") {
					return "(" + result + ")"
				}
				return result
			}
		}
		op := f.unaryOp(e.Operator)
		operand := f.expr(e.Operand, precedenceUnary, fullyParenthesized)
		result := op + operand
		forced := fullyParenthesized && parentPrecedence != precedenceLowest
		if parentPrecedence > precedenceUnary || forced {
			return "(" + result + ")"
		}
		return result

	case *ir.BinaryExpr:
		return f.binary(e, parentPrecedence, fullyParenthesized)

	case *ir.TernaryExpr:
		prec := precedenceTernary
		cond := f.expr(e.Condition, prec+1, fullyParenthesized)
		// The `|' delimits the consequent, so Toast prints it unbracketed.
		then := f.expr(e.ThenExpr, precedenceLowest, fullyParenthesized)
		els := f.expr(e.ElseExpr, prec+1, fullyParenthesized)
		result := cond + " ? " + then + " | " + els
		if prec < parentPrecedence {
			return "(" + result + ")"
		}
		return result

	case *ir.IndexBoundaryExpr:
		if e.Boundary == ir.IndexFirst {
			// A caret followed by a property dot would lex as `^.` (XOR).
			if parentPrecedence >= precedenceProperty {
				return "(^)"
			}
			return "^"
		}
		return "$"

	case *ir.IndexExpr:
		base := f.expr(e.Expr, precedenceProperty, fullyParenthesized)
		index := f.expr(e.Index, precedenceLowest, fullyParenthesized)
		return base + "[" + index + "]"

	case *ir.RangeExpr:
		base := f.expr(e.Expr, precedenceProperty, fullyParenthesized)
		start := f.expr(e.Start, precedenceLowest, fullyParenthesized)
		end := f.expr(e.End, precedenceLowest, fullyParenthesized)
		// NO spaces around ..
		return base + "[" + start + ".." + end + "]"

	case *ir.PropertyExpr:
		return f.property(e, fullyParenthesized)

	case *ir.VerbCallExpr:
		name := constantName(e.Verb, e.VerbExpr)
		if isSystemObject(e.Expr) && name != "" {
			return "$" + f.name(e.Pos, name) + "(" + f.args(e.Args, fullyParenthesized) + ")"
		}
		base := f.expr(e.Expr, precedenceProperty, fullyParenthesized)
		var verb string
		if name != "" {
			verb = f.name(e.Pos, name)
		} else {
			verb = "(" + f.expr(e.VerbExpr, precedenceLowest, fullyParenthesized) + ")"
		}
		args := f.args(e.Args, fullyParenthesized)
		return base + ":" + verb + "(" + args + ")"

	case *ir.BuiltinCallExpr:
		args := f.args(e.Args, fullyParenthesized)
		// Toast prints the name the builtin is registered under, always lower case.
		return f.name(e.Pos, strings.ToLower(e.Name)) + "(" + args + ")"

	case *ir.SpliceExpr:
		// The parser lets @ capture a whole expression, assignments included,
		// and Toast prints the spliced expression unbracketed.
		result := "@" + f.expr(e.Expr, precedenceLowest, fullyParenthesized)
		if parentPrecedence > precedenceTernary {
			return "(" + result + ")"
		}
		return result

	case *ir.CatchExpr:
		// Toast prints the caught expression unbracketed; `!' ends it.
		result := "`" + f.expr(e.Expr, precedenceLowest, fullyParenthesized)
		result += " ! " + f.codes(e.IsAny, e.Codes, fullyParenthesized)
		if e.Default != nil {
			result += " => " + f.expr(e.Default, precedenceLowest, fullyParenthesized)
		}
		return result + "'"

	case *ir.AssignExpr:
		prec := precedenceAssign
		target := f.target(e.Target, fullyParenthesized)
		// Toast prints the assigned value unbracketed, fully-paren or not.
		value := f.expr(e.Value, precedenceLowest, fullyParenthesized)
		result := target + " = " + value
		if prec < parentPrecedence {
			return "(" + result + ")"
		}
		return result

	case *ir.ListExpr:
		var elements []string
		for _, elem := range e.Elements {
			elements = append(elements, f.expr(elem, precedenceLowest, fullyParenthesized))
		}
		return "{" + strings.Join(elements, ", ") + "}"

	case *ir.ListRangeExpr:
		start := f.expr(e.Start, precedenceLowest, fullyParenthesized)
		end := f.expr(e.End, precedenceLowest, fullyParenthesized)
		return "{" + start + ".." + end + "}"

	case *ir.MapExpr:
		var pairs []string
		for _, pair := range e.Pairs {
			key := f.expr(pair.Key, precedenceLowest, fullyParenthesized)
			val := f.expr(pair.Value, precedenceLowest, fullyParenthesized)
			pairs = append(pairs, key+" -> "+val)
		}
		// Toast's unparser gives a map no precedence, so every operand
		// position brackets it.
		if parentPrecedence != precedenceLowest {
			return "([" + strings.Join(pairs, ", ") + "])"
		}
		return "[" + strings.Join(pairs, ", ") + "]"

	default:
		return f.fail(ir.Position{}, fmt.Errorf("unsupported expression %T", expr))
	}
}

// isSystemObject reports whether expr is the literal #0, which Toast spells
// `$' before a property or verb name.
func isSystemObject(expr ir.Expr) bool {
	lit, ok := expr.(*ir.LiteralExpr)
	return ok && lit.Kind == ir.LiteralObj && lit.ObjID == 0
}

// constantName returns the property or verb name that prints without
// parentheses: the static name, or a constant string that is an identifier
// (Toast unparse_name_expr). It returns "" for any other name expression.
func constantName(static string, dynamic ir.Expr) string {
	if static != "" {
		return static
	}
	if lit, ok := dynamic.(*ir.LiteralExpr); ok && lit.Kind == ir.LiteralString && IsIdentifier(lit.StringValue) {
		return lit.StringValue
	}
	return ""
}

// property handles property access with #0.prop → $prop conversion
func (f *mooFormatter) property(e *ir.PropertyExpr, fullyParenthesized bool) string {
	name := constantName(e.Property, e.PropertyExpr)
	if isSystemObject(e.Expr) && name != "" {
		return "$" + f.name(e.Pos, name)
	}

	// Otherwise use obj.property syntax
	base := f.expr(e.Expr, precedenceProperty, fullyParenthesized)
	// A folded nonnegative integer is also printed bare.
	if lit, ok := ir.NumericLiteral(e.Expr); ok && lit.Kind == ir.LiteralInt && !strings.HasPrefix(base, "(") {
		// Digits followed by a dot would lex as a float (Toast unparse.cc).
		base += " "
	}
	if name != "" {
		return base + "." + f.name(e.Pos, name)
	}
	// Dynamic property
	return base + ".(" + f.expr(e.PropertyExpr, precedenceLowest, fullyParenthesized) + ")"
}

// binary handles binary expressions with proper precedence
func (f *mooFormatter) binary(e *ir.BinaryExpr, parentPrecedence int, fullyParenthesized bool) string {
	spec, ok := binaryOperatorBySemantic(e.Operator)
	if !ok {
		return f.fail(e.Pos, fmt.Errorf("unsupported binary operator %d", e.Operator))
	}
	leftPrecedence, rightPrecedence := spec.precedence, spec.precedence+1
	if spec.associativity == associateRight {
		leftPrecedence, rightPrecedence = spec.precedence+1, spec.precedence
	}
	left := f.expr(e.Left, leftPrecedence, fullyParenthesized)
	right := f.expr(e.Right, rightPrecedence, fullyParenthesized)

	result := left + " " + spec.spelling + " " + right

	if spec.precedence < parentPrecedence || (fullyParenthesized && parentPrecedence != precedenceLowest) {
		return "(" + result + ")"
	}
	return result
}

// unaryOp converts a unary operator to its string representation
func (f *mooFormatter) unaryOp(op ir.UnaryOperator) string {
	if spelling, ok := UnaryOperatorSpelling(op); ok {
		return spelling
	}
	return f.fail(ir.Position{}, fmt.Errorf("unsupported unary operator %d", op))
}

// target formats the sealed assignment target family.
func (f *mooFormatter) target(target ir.Target, fullyParenthesized bool) string {
	switch target := target.(type) {
	case *ir.VariableTarget:
		return f.varName(target.Pos, target.Name)
	case *ir.PropertyTarget:
		// Toast prints an assigned property like any property, `$name' included.
		return f.property(&ir.PropertyExpr{Pos: target.Pos, Expr: target.Object, Property: target.Name, PropertyExpr: target.NameExpr}, fullyParenthesized)
	case *ir.IndexTarget:
		return f.target(target.Collection, fullyParenthesized) + "[" + f.expr(target.Index, precedenceLowest, fullyParenthesized) + "]"
	case *ir.RangeTarget:
		return f.target(target.Collection, fullyParenthesized) + "[" + f.expr(target.Start, precedenceLowest, fullyParenthesized) + ".." + f.expr(target.End, precedenceLowest, fullyParenthesized) + "]"
	case *ir.DestructuringTarget:
		bindings := make([]string, len(target.Bindings))
		for i, binding := range target.Bindings {
			switch binding := binding.(type) {
			case *ir.RequiredBinding:
				bindings[i] = f.varName(binding.Pos, binding.Name)
			case *ir.OptionalBinding:
				bindings[i] = "?" + f.varName(binding.Pos, binding.Name)
				if binding.Default != nil {
					bindings[i] += " = " + f.expr(binding.Default, precedenceLowest, fullyParenthesized)
				}
			case *ir.RestBinding:
				bindings[i] = "@" + f.varName(binding.Pos, binding.Name)
			default:
				return f.fail(ir.Position{}, fmt.Errorf("unsupported binding %T", binding))
			}
		}
		return "{" + strings.Join(bindings, ", ") + "}"
	default:
		return f.fail(ir.Position{}, fmt.Errorf("unsupported target %T", target))
	}
}

func (f *mooFormatter) varName(pos ir.Position, name string) string {
	name = f.name(pos, name)
	key := strings.ToUpper(name)
	if spelling := moonames.BuiltinVariableSpelling(key); spelling != "" {
		return spelling
	}
	if spelling := f.spellings[key]; spelling != "" {
		return spelling
	}
	return name
}

func (f *mooFormatter) literal(v *ir.LiteralExpr) string {
	switch v.Kind {
	case ir.LiteralInt:
		// A minus is a unary expression, not part of an integer token. Spell
		// wrapped negative tokens as unsigned so reparsing preserves the IR.
		return strconv.FormatUint(uint64(v.IntValue), 10)
	case ir.LiteralFloat:
		if math.IsInf(v.FloatValue, 0) || math.IsNaN(v.FloatValue) {
			return f.fail(v.Pos, fmt.Errorf("nonfinite float has no MOO literal spelling"))
		}
		spelled := floattext.Format(v.FloatValue)
		if f.options.ToastFloats {
			return spelled
		}
		// Toast's 15 significant digits can name a different float; source
		// that is parsed again needs the exact value.
		if parsed, err := strconv.ParseFloat(spelled, 64); err == nil && parsed == v.FloatValue {
			return spelled
		}
		spelled = strconv.FormatFloat(v.FloatValue, 'g', -1, 64)
		if !strings.ContainsAny(spelled, ".eE") {
			spelled += ".0"
		}
		return spelled
	case ir.LiteralString:
		if strings.IndexByte(v.StringValue, 0) >= 0 {
			return f.fail(v.Pos, ErrNULInSource)
		}
		if strings.Contains(v.StringValue, "\n") {
			return f.fail(v.Pos, fmt.Errorf("newline is not representable in a MOO string literal"))
		}
		return quoteMOOString(v.StringValue)
	case ir.LiteralBool:
		if v.BoolValue {
			return "true"
		}
		return "false"
	case ir.LiteralObj:
		return fmt.Sprintf("#%d", v.ObjID)
	case ir.LiteralErr:
		return f.errorName(v.Pos, v.ErrorName)
	default:
		return f.fail(v.Pos, fmt.Errorf("unsupported literal kind %d", v.Kind))
	}
}

// name keeps MOO lexical representability in the frontend. Semantic validation
// requires a name but does not embed this language-specific token grammar.
func (f *mooFormatter) name(pos ir.Position, name string) string {
	if strings.IndexByte(name, 0) >= 0 {
		return f.fail(pos, ErrNULInSource)
	}
	lexer := NewLexer(name)
	token := lexer.NextToken()
	if token.Type != TOKEN_IDENTIFIER || token.Value != name || lexer.NextToken().Type != TOKEN_EOF {
		return f.fail(pos, fmt.Errorf("name %q has no MOO identifier spelling", name))
	}
	return name
}

func (f *mooFormatter) errorName(pos ir.Position, name string) string {
	if strings.IndexByte(name, 0) >= 0 {
		return f.fail(pos, ErrNULInSource)
	}
	if !isErrorName(name) {
		return f.fail(pos, fmt.Errorf("unknown MOO error name %q", name))
	}
	return name
}

// quoteMOOString emits a string literal using MOO's escape rules. A backslash
// only quotes the byte immediately following it, so only quotes and backslashes
// need escaping; representable bytes are preserved verbatim. Public formatter
// paths reject NUL and string newlines before returning any source.
func quoteMOOString(value string) string {
	var quoted strings.Builder
	quoted.Grow(len(value) + 2)
	quoted.WriteByte('"')
	for i := 0; i < len(value); i++ {
		if value[i] == '"' || value[i] == '\\' {
			quoted.WriteByte('\\')
		}
		quoted.WriteByte(value[i])
	}
	quoted.WriteByte('"')
	return quoted.String()
}

// args converts argument expressions to a comma-separated string
// codes spells an except arm's or catch expression's codes: ANY or an
// argument list.
func (f *mooFormatter) codes(isAny bool, codes []ir.Expr, fullyParenthesized bool) string {
	if isAny {
		return "ANY"
	}
	return f.args(codes, fullyParenthesized)
}

func (f *mooFormatter) args(args []ir.Expr, fullyParenthesized bool) string {
	if len(args) == 0 {
		return ""
	}
	var parts []string
	for _, arg := range args {
		parts = append(parts, f.expr(arg, precedenceLowest, fullyParenthesized))
	}
	return strings.Join(parts, ", ")
}
