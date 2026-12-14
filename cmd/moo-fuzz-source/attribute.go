package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/MongooseMoo/barn/ir"
	"github.com/MongooseMoo/barn/parser"
)

// unattributed is the producer of a differing value no single return
// expression accounts for: no return could have given both engines' values
// (they took different paths), or the returns that could disagree on what
// produced the difference.
const unattributed = "unattributed"

type attributeInput struct {
	Source string `json:"source"`
	Toast  string `json:"toast"`
	Barn   string `json:"barn"`
}

type producerRecord struct {
	Producer string `json:"producer"`
	Error    string `json:"error,omitempty"`
}

// attributeValues reads one JSON object per line, {"source", "toast",
// "barn"} (a program and the value each engine says it returned, as the
// engines print it), and prints one {"producer"} line per input, with
// "error" when the source does not parse.
func attributeValues(inputs io.Reader, out io.Writer) error {
	encoder := json.NewEncoder(out)
	scanner := bufio.NewScanner(inputs)
	scanner.Buffer(nil, 64<<20)
	for scanner.Scan() {
		var input attributeInput
		if err := json.Unmarshal(scanner.Bytes(), &input); err != nil {
			return fmt.Errorf("stdin line is not a JSON object: %w", err)
		}
		record := producerRecord{}
		var err error
		record.Producer, err = valueProducer(input.Source, input.Toast, input.Barn)
		if err != nil {
			record.Error = err.Error()
		}
		if err := encoder.Encode(record); err != nil {
			return err
		}
	}
	return scanner.Err()
}

// valueProducer names the builtin or operator of source that produced the
// part where the two returned values differ. The differing part is the
// first differing element, descending through lists both values hold at the
// same length. The candidates are the program's return expressions (outside
// fork bodies) whose literal parts agree with both values. Each candidate
// is followed down the differing element's path through its list
// constructors; where that stops, the expression's builtin or operator is
// the producer. With one distinct producer among the candidates, that is the
// answer; otherwise it is unattributed. A value that does not parse as a
// MOO literal rules no candidate out and has no differing element below the
// whole value.
func valueProducer(source, toast, barn string) (string, error) {
	program, err := parser.NewParser(source).ParseProgram()
	if err != nil {
		return unattributed, err
	}
	toastValue, barnValue := parseValue(toast), parseValue(barn)
	path := differingPath(toastValue, barnValue)
	producers := map[string]bool{}
	for _, candidate := range returnExprs(program) {
		if consistent(candidate, toastValue) && consistent(candidate, barnValue) {
			producers[producerAt(candidate, path)] = true
		}
	}
	only := unattributed
	for producer := range producers {
		if len(producers) == 1 {
			only = producer
		}
	}
	return only, nil
}

// nonFinite maps each spelling both engines print for a NaN or infinity
// (internal/floattext, glibc's with ".0" appended), which is not MOO syntax,
// to the identifier parseValue reads it as. No printed value holds an
// identifier, so these stand for nothing else.
var nonFinite = map[string]string{
	"-nan.0": "nonfinite_negative_nan", "nan.0": "nonfinite_nan",
	"-inf.0": "nonfinite_negative_inf", "inf.0": "nonfinite_inf",
}

// spellNonFinite replaces each non-finite float spelling outside string
// literals in a printed value with its nonFinite identifier.
func spellNonFinite(text string) string {
	var out strings.Builder
	for i := 0; i < len(text); {
		if text[i] == '"' {
			end := i + 1
			for end < len(text) && text[end] != '"' {
				if text[end] == '\\' {
					end++
				}
				end++
			}
			end = min(end+1, len(text))
			out.WriteString(text[i:end])
			i = end
			continue
		}
		replaced := false
		for spelling, name := range nonFinite {
			if strings.HasPrefix(text[i:], spelling) && (i == 0 || !isWordByte(text[i-1])) &&
				(i+len(spelling) == len(text) || !isWordByte(text[i+len(spelling)])) {
				out.WriteString(name)
				i += len(spelling)
				replaced = true
				break
			}
		}
		if !replaced {
			out.WriteByte(text[i])
			i++
		}
	}
	return out.String()
}

func isWordByte(b byte) bool {
	return b == '_' || b == '.' || '0' <= b && b <= '9' || 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z'
}

// parseValue parses an engine's printed value as a MOO literal: literals,
// negated numbers, non-finite floats, lists without splices, and maps of
// those. Anything else is nil.
func parseValue(text string) ir.Expr {
	program, err := parser.NewParser("return " + spellNonFinite(text) + ";").ParseProgram()
	if err != nil || len(program.Statements) != 1 {
		return nil
	}
	statement, ok := program.Statements[0].(*ir.ReturnStmt)
	if !ok || statement.Value == nil || !isValue(statement.Value) {
		return nil
	}
	return statement.Value
}

func isValue(expr ir.Expr) bool {
	if literal, ok := ir.NumericLiteral(expr); ok {
		return literal.Kind == ir.LiteralInt || literal.Kind == ir.LiteralFloat
	}
	switch e := expr.(type) {
	case *ir.LiteralExpr:
		return true
	case *ir.IdentifierExpr:
		return isNonFinite(e.Name)
	case *ir.ListExpr:
		for _, element := range e.Elements {
			if !isValue(element) {
				return false
			}
		}
		return true
	case *ir.MapExpr:
		for _, pair := range e.Pairs {
			if !isValue(pair.Key) || !isValue(pair.Value) {
				return false
			}
		}
		return true
	}
	return false
}

func isNonFinite(name string) bool {
	for _, known := range nonFinite {
		if name == known {
			return true
		}
	}
	return false
}

// sameValue reports whether two expressions are the same literal value.
func sameValue(a, b ir.Expr) bool {
	if x, ok := ir.NumericLiteral(a); ok {
		y, ok := ir.NumericLiteral(b)
		return ok && x.Kind == y.Kind && x.IntValue == y.IntValue && x.FloatValue == y.FloatValue
	}
	switch x := a.(type) {
	case *ir.IdentifierExpr:
		y, ok := b.(*ir.IdentifierExpr)
		return ok && isNonFinite(x.Name) && x.Name == y.Name
	case *ir.LiteralExpr:
		y, ok := b.(*ir.LiteralExpr)
		return ok && x.Kind == y.Kind && x.StringValue == y.StringValue && x.BoolValue == y.BoolValue &&
			x.ObjID == y.ObjID && x.ErrorName == y.ErrorName
	case *ir.ListExpr:
		y, ok := b.(*ir.ListExpr)
		if !ok || len(x.Elements) != len(y.Elements) {
			return false
		}
		for i := range x.Elements {
			if !sameValue(x.Elements[i], y.Elements[i]) {
				return false
			}
		}
		return true
	case *ir.MapExpr:
		y, ok := b.(*ir.MapExpr)
		if !ok || len(x.Pairs) != len(y.Pairs) {
			return false
		}
		for i := range x.Pairs {
			if !sameValue(x.Pairs[i].Key, y.Pairs[i].Key) || !sameValue(x.Pairs[i].Value, y.Pairs[i].Value) {
				return false
			}
		}
		return true
	}
	return false
}

// differingPath is the 1-based list positions down to the first differing
// element, descending while both values are lists of one length.
func differingPath(a, b ir.Expr) []int {
	x, ok := a.(*ir.ListExpr)
	y, ok2 := b.(*ir.ListExpr)
	if !ok || !ok2 || len(x.Elements) != len(y.Elements) {
		return nil
	}
	for i := range x.Elements {
		if !sameValue(x.Elements[i], y.Elements[i]) {
			return append([]int{i + 1}, differingPath(x.Elements[i], y.Elements[i])...)
		}
	}
	return nil
}

// consistent reports whether expr could evaluate to value: a literal must
// equal it, a list constructor without splices must match it element by
// element, and anything else could give anything. A nil (unparsed) value
// rules nothing out.
func consistent(expr, value ir.Expr) bool {
	if value == nil {
		return true
	}
	if isValue(expr) {
		return sameValue(expr, value)
	}
	list, ok := expr.(*ir.ListExpr)
	if !ok {
		return true
	}
	got, ok := value.(*ir.ListExpr)
	if !ok {
		return false
	}
	if hasSplice(list) {
		return true
	}
	if len(got.Elements) != len(list.Elements) {
		return false
	}
	for i, element := range list.Elements {
		if !consistent(element, got.Elements[i]) {
			return false
		}
	}
	return true
}

func hasSplice(list *ir.ListExpr) bool {
	for _, element := range list.Elements {
		if _, ok := element.(*ir.SpliceExpr); ok {
			return true
		}
	}
	return false
}

// producerAt follows path down expr's list constructors and names the
// builtin or operator where it stops.
func producerAt(expr ir.Expr, path []int) string {
	if list, ok := expr.(*ir.ListExpr); ok && len(path) > 0 && !hasSplice(list) && path[0] <= len(list.Elements) {
		return producerAt(list.Elements[path[0]-1], path[1:])
	}
	return producerName(expr)
}

// producerName names the builtin or operator that evaluates expr. An index
// or range whose base is (through further indexes and ranges) a builtin
// call also names that builtin.
func producerName(expr ir.Expr) string {
	switch e := expr.(type) {
	case *ir.BuiltinCallExpr:
		return strings.ToLower(e.Name) + "()"
	case *ir.BinaryExpr:
		return e.Operator.String()
	case *ir.UnaryExpr:
		return e.Operator.String()
	case *ir.IndexExpr:
		return "index" + baseBuiltin(e.Expr)
	case *ir.RangeExpr:
		return "range" + baseBuiltin(e.Expr)
	case *ir.PropertyExpr:
		return "property"
	case *ir.VerbCallExpr:
		return "verb call"
	case *ir.TernaryExpr:
		return "conditional"
	case *ir.CatchExpr:
		return "catch"
	case *ir.AssignExpr:
		return "assignment"
	case *ir.IdentifierExpr:
		return "variable"
	case *ir.ListExpr:
		return "list"
	case *ir.MapExpr:
		return "map"
	case *ir.LiteralExpr:
		return "literal"
	case *ir.IndexBoundaryExpr:
		return "index boundary"
	case *ir.ListRangeExpr:
		return "list range"
	}
	return fmt.Sprintf("%T", expr)
}

func baseBuiltin(expr ir.Expr) string {
	for {
		switch e := expr.(type) {
		case *ir.IndexExpr:
			expr = e.Expr
		case *ir.RangeExpr:
			expr = e.Expr
		case *ir.BuiltinCallExpr:
			return " of " + strings.ToLower(e.Name) + "()"
		default:
			return ""
		}
	}
}

// returnExprs is the value of every return statement of program that can
// end it, a bare return's being 0. A return in a fork body ends the forked
// task, not the program.
func returnExprs(program *ir.Program) []ir.Expr {
	var found []ir.Expr
	walk(program, func(node any) bool {
		switch node := node.(type) {
		case *ir.ForkStmt:
			return false
		case *ir.ReturnStmt:
			if node.Value == nil {
				found = append(found, &ir.LiteralExpr{Kind: ir.LiteralInt})
			} else {
				found = append(found, node.Value)
			}
			return false
		}
		return true
	})
	return found
}
