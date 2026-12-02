package compiler

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/ir"
	"github.com/MongooseMoo/barn/parser"
	"github.com/MongooseMoo/barn/sourcekey"
)

func TestCompileFlatElseIfDoesNotConsumeNestingDepth(t *testing.T) {
	source := []string{"if (0)", "return 1;"}
	for range ir.MaxNestingDepth {
		source = append(source, "elseif (0)", "return 2;")
	}
	source = append(source, "elseif (1)", "return 3;", "else", "return 4;", "endif")
	program, diagnostics := New(nil).CompileMOO(source)
	if program == nil || len(diagnostics) != 0 {
		t.Fatalf("flat if compilation: %v", diagnostics)
	}
}

func TestFlatElseIfPreservesSavedProgramLayout(t *testing.T) {
	source := "if (a)\nreturn 1;\nelseif (b)\nreturn 2;\nelseif (c)\nreturn 3;\nelse\nif (d)\nreturn 4;\nendif\nendif"
	program, err := parser.NewParser(source).ParseProgram()
	if err != nil {
		t.Fatal(err)
	}
	compileLayout := func() (*lowerer, [32]byte, *NativeProgramLayout) {
		t.Helper()
		lines := numberStatements(program, parser.ElseIfArms(source, program))
		lower, compiled, err := lowerProgram(nil, lines, program, true)
		if err != nil {
			t.Fatal(err)
		}
		names, err := NativeVariableNames(program, 4)
		if err != nil {
			t.Fatal(err)
		}
		native, err := NativeLayout(program, names, 4)
		if err != nil {
			t.Fatal(err)
		}
		return lower, compiled.Fingerprint(), native
	}
	flatLower, flat, flatNative := compileLayout()

	// Recreate the old parser's lowering with the original nodes and positions.
	root := program.Statements[0].(*ir.IfStmt)
	arms, otherwise := root.ElseIf, root.Else
	for index := len(arms) - 1; index >= 0; index-- {
		arms[index].Else = otherwise
		otherwise = []ir.Stmt{arms[index]}
	}
	root.ElseIf, root.Else = nil, otherwise

	nestedLower, nested, nestedNative := compileLayout()
	if flat != nested || !reflect.DeepEqual(flatLower.program.LineInfo, nestedLower.program.LineInfo) {
		t.Fatal("flat elseif changed the saved program fingerprint or line table")
	}
	if !reflect.DeepEqual(flatNative, nestedNative) {
		t.Fatal("flat elseif changed the native checkpoint layout")
	}
}

func TestCompileParserDepthLimitDiagnosticsAndCache(t *testing.T) {
	for _, depth := range []int{255, 256, 257, 2560} {
		c := New(nil)
		lines := []string{"return " + strings.Repeat("!", depth) + "1;"}
		program, diagnostics := c.CompileMOO(lines)
		if depth <= ir.MaxNestingDepth {
			if program == nil || len(diagnostics) != 0 {
				t.Fatalf("depth %d: %v / %v", depth, program, diagnostics)
			}
			continue
		}
		if program != nil || len(diagnostics) != 1 || diagnostics[0].Stage != SyntaxStage || diagnostics[0].Position.Line != 1 || diagnostics[0].Message != "syntax error" || !errors.Is(diagnostics[0].Detail, ir.ErrMaxNestingDepth) {
			t.Fatalf("depth %d: %v / %v", depth, program, diagnostics)
		}
		if diagnostics[0].Detail.Error() != "maximum nesting depth exceeded (max 256)" {
			t.Fatal("limit detail changed")
		}
		if _, cached := c.cache.get(sourcekey.Of(lines)); cached {
			t.Fatal("over-limit source entered cache")
		}
	}
}

func TestBytecodeEntryValidatesDirectIRDepthBoundaries(t *testing.T) {
	for _, depth := range []int{255, 256, 257, 2560} {
		var expr ir.Expr = &ir.LiteralExpr{Kind: ir.LiteralInt}
		for range depth {
			expr = &ir.UnaryExpr{Operator: ir.UnaryNot, Operand: expr}
		}
		program, err := newLowerer(nil).compileProgram(&ir.Program{Statements: []ir.Stmt{&ir.ReturnStmt{Value: expr}}})
		if depth <= ir.MaxNestingDepth {
			if program == nil || err != nil {
				t.Fatalf("direct depth %d: %v / %v", depth, program, err)
			}
		} else if program != nil || !errors.Is(err, ir.ErrMaxNestingDepth) {
			t.Fatalf("direct depth %d: %v / %v", depth, program, err)
		}
	}
}
