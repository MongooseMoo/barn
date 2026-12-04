package parser

import (
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/ir"
)

func TestVerbCallArgumentLists(t *testing.T) {
	for _, callee := range []string{"o:f", "$f", "o:(name)"} {
		for _, args := range []string{"1,", "1, 2,", "@args,"} {
			source := "return " + callee + "(" + args + ");"
			t.Run(source, func(t *testing.T) {
				program, diagnostics := NewParser(source).ParseProgramWithDiagnostics(nil)
				if program != nil || len(diagnostics) != 1 || diagnostics[0].Msg != "syntax error" || diagnostics[0].Position.Offset != strings.LastIndex(source, ")") {
					t.Fatalf("trailing comma: got program %v and diagnostics %v", program, diagnostics)
				}
			})
		}
		for _, test := range []struct {
			args   string
			count  int
			splice bool
		}{
			{"", 0, false},
			{"1", 1, false},
			{"1, 2", 2, false},
			{"1, @args", 2, true},
		} {
			source := "return " + callee + "(" + test.args + ");"
			t.Run(source, func(t *testing.T) {
				program, err := NewParser(source).ParseProgram()
				if err != nil {
					t.Fatal(err)
				}
				value := program.Statements[0].(*ir.ReturnStmt).Value
				call, ok := value.(*ir.VerbCallExpr)
				if !ok || len(call.Args) != test.count {
					t.Fatalf("got %#v, want a verb call with %d arguments", value, test.count)
				}
				if test.count > 0 {
					if _, ok := call.Args[test.count-1].(*ir.SpliceExpr); ok != test.splice {
						t.Fatalf("last argument splice = %v, want %v", ok, test.splice)
					}
				}
			})
		}
	}
}

// MOO's grammar admits no trailing comma in a list, map or scatter: Toast
// compiles each of these to "syntax error" (issue #871, where Barn ran
// `{a,} = {1}; return rest;` and raised E_VARNF instead).
func TestTrailingCommaIsSyntaxError(t *testing.T) {
	for _, source := range []string{
		"{a,} = {1}; return rest;",
		"{a, b,} = {1, 2};",
		"{a, ?b,} = {1};",
		"{a, @r,} = {1};",
		"return {1, 2, 3,};",
		"return {@a,};",
		`return ["a" -> 1, "b" -> 2,];`,
	} {
		t.Run(source, func(t *testing.T) {
			if _, err := NewParser(source).ParseProgram(); err == nil {
				t.Fatalf("ParseProgram(%q) succeeded, want syntax error", source)
			}
		})
	}
}
