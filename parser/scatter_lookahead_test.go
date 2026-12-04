package parser

import (
	"strconv"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/ir"
)

func TestBraceLookaheadPreservesNestedOptionalScatter(t *testing.T) {
	src := `return {["key" -> 0 || {?first = ({?second = 4} = raw)} = branch], {flag ? 1 | 2}};`
	program, err := NewParser(src).ParseProgram()
	if err != nil {
		t.Fatal(err)
	}
	list := program.Statements[0].(*ir.ReturnStmt).Value.(*ir.ListExpr)
	mapping := list.Elements[0].(*ir.MapExpr)
	operator := mapping.Pairs[0].Value.(*ir.BinaryExpr)
	outer, ok := operator.Right.(*ir.AssignExpr)
	if !ok {
		t.Fatalf("right operand = %T, want optional scatter assignment", operator.Right)
	}
	first := outer.Target.(*ir.DestructuringTarget).Bindings[0].(*ir.OptionalBinding)
	inner := first.Default.(*ir.AssignExpr)
	second := inner.Target.(*ir.DestructuringTarget).Bindings[0].(*ir.OptionalBinding)
	if first.Name != "first" || second.Name != "second" {
		t.Fatalf("nested bindings = %q, %q", first.Name, second.Name)
	}
	sibling := list.Elements[1].(*ir.ListExpr)
	if len(sibling.Elements) != 1 {
		t.Fatalf("sibling list has %d elements", len(sibling.Elements))
	}
}

func TestBraceLookaheadDoesNotPublishSpeculativeLexicalError(t *testing.T) {
	src := "return {{?a}, \"missing\n};"
	_, diagnostics := NewParser(src).ParseProgramWithDiagnostics(nil)
	if len(diagnostics) != 1 || diagnostics[0].Msg != "syntax error" ||
		diagnostics[0].Position.Offset != strings.IndexByte(src, '?') {
		t.Fatalf("diagnostics = %v, want one syntax error at the optional marker", diagnostics)
	}
}

func BenchmarkParseBraceLists(b *testing.B) {
	for _, depth := range []int{1, 12, 32} {
		b.Run(strconv.Itoa(depth), func(b *testing.B) {
			fields := `"unit", "label", "braces: {[]}", "escaped: \"quoted\""`
			source := "return " + strings.Repeat("{", depth) + fields + strings.Repeat("}", depth) + ";"
			b.ReportAllocs()
			for b.Loop() {
				if _, err := NewParser(source).ParseProgram(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
