package parser

import (
	"github.com/MongooseMoo/barn/ir"
	"testing"
)

func TestParseExpressionStatementRequiresSemicolonAtEOF(t *testing.T) {
	p := NewParser(`delete_property(#0, "recycle_log")`)
	if _, err := p.ParseProgram(); err == nil {
		t.Fatal("ParseProgram() succeeded, want error for missing trailing semicolon")
	}
}

func TestParseExpressionStatementRequiresSeparatorBetweenStatements(t *testing.T) {
	p := NewParser(`delete_property(#0, "a") delete_property(#0, "b");`)
	if _, err := p.ParseProgram(); err == nil {
		t.Fatal("ParseProgram() succeeded, want error for missing separator")
	}
}

func TestElseIfParsesAsSiblingArms(t *testing.T) {
	program, err := NewParser("if (a)\nreturn 1;\nelseif (b)\nreturn 2;\nelseif (c)\nreturn 3;\nelse\nif (d)\nreturn 4;\nendif\nendif").ParseProgram()
	if err != nil {
		t.Fatalf("ParseProgram() error = %v", err)
	}

	root, ok := program.Statements[0].(*ir.IfStmt)
	if !ok {
		t.Fatalf("root = %T, want *ir.IfStmt", program.Statements[0])
	}
	if len(root.ElseIf) != 2 {
		t.Fatalf("elseif count = %d, want 2", len(root.ElseIf))
	}
	if len(root.Else) != 1 {
		t.Fatalf("final else length = %d, want 1", len(root.Else))
	}
	nested, ok := root.Else[0].(*ir.IfStmt)
	if !ok || nested.Position().Line != 8 {
		t.Fatalf("final else = %v, want nested if on line 8", root.Else)
	}
	second, third := root.ElseIf[0], root.ElseIf[1]
	if root.Position().Line != 1 || second.Position().Line != 3 || third.Position().Line != 5 {
		t.Fatalf("conditional lines = %d, %d, %d; want 1, 3, 5", root.Position().Line, second.Position().Line, third.Position().Line)
	}
}

func TestTryFormsLowerToOneSemanticStatement(t *testing.T) {
	tests := []struct {
		name          string
		source        string
		wantHandlers  int
		wantFinalizer bool
	}{
		{
			name:         "handlers only",
			source:       "try\nreturn 1;\nexcept detail (E_DIV)\nreturn detail;\nendtry",
			wantHandlers: 1,
		},
		{
			name:          "finalizer only",
			source:        "try\nreturn 1;\nfinally\nreturn 2;\nendtry",
			wantFinalizer: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			program, err := NewParser(test.source).ParseProgram()
			if err != nil {
				t.Fatalf("ParseProgram() error = %v", err)
			}

			tryStmt, ok := program.Statements[0].(*ir.TryStmt)
			if !ok {
				t.Fatalf("statement = %T, want *verb.TryStmt", program.Statements[0])
			}
			if len(tryStmt.Handlers) != test.wantHandlers {
				t.Fatalf("handler count = %d, want %d", len(tryStmt.Handlers), test.wantHandlers)
			}
			if (tryStmt.Finalizer != nil) != test.wantFinalizer {
				t.Fatalf("finalizer present = %t, want %t", tryStmt.Finalizer != nil, test.wantFinalizer)
			}
		})
	}
}

// Toast's grammar (parser.y:277-288) has try/except and try/finally but no
// try/except/finally, so a finally after an except clause is a syntax error
// (issue #874: Barn returned 0 where the Toast oracle refused to compile).
func TestTryExceptFinallyIsSyntaxError(t *testing.T) {
	for _, source := range []string{
		"try return 1 / e; except ereturn  (ANY) 0; finally 1; endtry",
		"try\nreturn 1;\nexcept (E_DIV)\nreturn 2;\nexcept (ANY)\nreturn 3;\nfinally\nreturn 4;\nendtry",
	} {
		if _, err := NewParser(source).ParseProgram(); err == nil {
			t.Errorf("ParseProgram(%q) succeeded, want syntax error", source)
		}
	}
}

func TestForFormsLowerToDistinctSemanticStatements(t *testing.T) {
	collectionProgram, err := NewParser("for value, key in (source)\nreturn value;\nendfor").ParseProgram()
	if err != nil {
		t.Fatalf("collection ParseProgram() error = %v", err)
	}
	collection, ok := collectionProgram.Statements[0].(*ir.CollectionLoopStmt)
	if !ok {
		t.Fatalf("collection statement = %T, want *verb.CollectionLoopStmt", collectionProgram.Statements[0])
	}
	if collection.Label != "" || collection.Value != "value" || collection.Index != "key" {
		t.Fatalf("collection bindings = (%q, %q, %q), want (\"\", value, key)", collection.Label, collection.Value, collection.Index)
	}

	rangeProgram, err := NewParser("for value in [start..finish]\nreturn value;\nendfor").ParseProgram()
	if err != nil {
		t.Fatalf("range ParseProgram() error = %v", err)
	}
	rangeLoop, ok := rangeProgram.Statements[0].(*ir.RangeLoopStmt)
	if !ok {
		t.Fatalf("range statement = %T, want *verb.RangeLoopStmt", rangeProgram.Statements[0])
	}
	if rangeLoop.Label != "" || rangeLoop.Value != "value" {
		t.Fatalf("range bindings = (%q, %q), want (\"\", value)", rangeLoop.Label, rangeLoop.Value)
	}
}

// Toast's for loop takes no label: "for acc z in [1..3]" and "for acc z in
// ({1})" are syntax errors there (issue #959), where Barn once read the first
// name as a label.
func TestForLoopRejectsLabelLikeToast(t *testing.T) {
	for _, source := range []string{
		"for acc z in [1..3]\nendfor",
		"for acc z in ({1})\nendfor",
		"for acc z, k in ({1})\nendfor",
		"n = 64;\ns = \"$    a\";\nfor acc z in [s:foo(3):look():(n)()..n]\nendfor\nn;",
	} {
		if _, err := NewParser(source).ParseProgram(); err == nil {
			t.Errorf("ParseProgram(%q) succeeded, want syntax error for a labeled for loop", source)
		}
	}
}

func TestRangeLoopRejectsIndexBindingLikeToast(t *testing.T) {
	_, err := NewParser("for value, index in [1..2]\nreturn value;\nendfor").ParseProgram()
	if err == nil {
		t.Fatal("ParseProgram() succeeded, want syntax error for range index binding")
	}
}

func TestAssignmentsLowerToSealedSemanticTargets(t *testing.T) {
	tests := []struct {
		name   string
		source string
		check  func(*testing.T, ir.Target)
	}{
		{"variable", "x = 1;", func(t *testing.T, target ir.Target) {
			if _, ok := target.(*ir.VariableTarget); !ok {
				t.Fatalf("target = %T, want *verb.VariableTarget", target)
			}
		}},
		{"property", "object.name = 1;", func(t *testing.T, target ir.Target) {
			if _, ok := target.(*ir.PropertyTarget); !ok {
				t.Fatalf("target = %T, want *verb.PropertyTarget", target)
			}
		}},
		{"index", "items[1] = 1;", func(t *testing.T, target ir.Target) {
			if _, ok := target.(*ir.IndexTarget); !ok {
				t.Fatalf("target = %T, want *verb.IndexTarget", target)
			}
		}},
		{"range", "items[1..2] = {};", func(t *testing.T, target ir.Target) {
			if _, ok := target.(*ir.RangeTarget); !ok {
				t.Fatalf("target = %T, want *verb.RangeTarget", target)
			}
		}},
		{"destructuring", "{a, ?b = 2, @rest} = {1};", func(t *testing.T, target ir.Target) {
			destructuring, ok := target.(*ir.DestructuringTarget)
			if !ok {
				t.Fatalf("target = %T, want *verb.DestructuringTarget", target)
			}
			if len(destructuring.Bindings) != 3 {
				t.Fatalf("binding count = %d, want 3", len(destructuring.Bindings))
			}
			if _, ok := destructuring.Bindings[0].(*ir.RequiredBinding); !ok {
				t.Fatalf("binding 0 = %T, want *verb.RequiredBinding", destructuring.Bindings[0])
			}
			if _, ok := destructuring.Bindings[1].(*ir.OptionalBinding); !ok {
				t.Fatalf("binding 1 = %T, want *verb.OptionalBinding", destructuring.Bindings[1])
			}
			if _, ok := destructuring.Bindings[2].(*ir.RestBinding); !ok {
				t.Fatalf("binding 2 = %T, want *verb.RestBinding", destructuring.Bindings[2])
			}
		}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			program, err := NewParser(test.source).ParseProgram()
			if err != nil {
				t.Fatalf("ParseProgram() error = %v", err)
			}
			statement := program.Statements[0].(*ir.ExprStmt)
			assignment := statement.Expr.(*ir.AssignExpr)
			test.check(t, assignment.Target)
		})
	}
}

func TestAssignmentRejectsNonTargetExpressionDuringParsing(t *testing.T) {
	if _, err := NewParser("1 = 2;").ParseProgram(); err == nil {
		t.Fatal("ParseProgram() succeeded, want invalid assignment target error")
	}
}

func TestDestructuringRejectsMultipleRestBindingsLikeToast(t *testing.T) {
	if _, err := NewParser("{@first, @second} = {1, 2};").ParseProgram(); err == nil {
		t.Fatal("ParseProgram() succeeded, want multiple rest binding error")
	}
}

func TestIndexMarkersLowerToSemanticBoundaries(t *testing.T) {
	program, err := NewParser("return items[^..$];").ParseProgram()
	if err != nil {
		t.Fatalf("ParseProgram() error = %v", err)
	}
	returnStmt := program.Statements[0].(*ir.ReturnStmt)
	rangeExpr := returnStmt.Value.(*ir.RangeExpr)
	first := rangeExpr.Start.(*ir.IndexBoundaryExpr)
	last := rangeExpr.End.(*ir.IndexBoundaryExpr)
	if first.Boundary != ir.IndexFirst || last.Boundary != ir.IndexLast {
		t.Fatalf("boundaries = (%v, %v), want (%v, %v)", first.Boundary, last.Boundary, ir.IndexFirst, ir.IndexLast)
	}
}
