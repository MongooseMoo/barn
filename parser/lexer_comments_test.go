package parser

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/ir"
)

func TestBlockCommentProgramContract(t *testing.T) {
	for _, source := range []string{
		"/* one */ return 7; /* last */",
		"/* one */\n /* two */ /* three */\nreturn 7;",
		"return 18 /* spacer */ / /* spacer */ 3;",
		"/* outer /* inner */ return 7;",
		`return "/* text */ // text";`,
		"/**/\t/**/\r\n/**/", "/****/ return 7;", "/* x ***/ return 7;",
	} {
		t.Run(source, func(t *testing.T) {
			if program, err := NewParser(source).ParseProgram(); err != nil || program == nil {
				t.Fatalf("valid program rejected: %v", err)
			}
		})
	}
	for _, source := range []string{
		"// one\nreturn 7;", "// one\n// two\nreturn 7;",
		"/* outer /* inner */ outer */ return 7;",
	} {
		t.Run(source, func(t *testing.T) {
			program, err := NewParser(source).ParseProgram()
			var syntax *ParseError
			if program != nil || !errors.As(err, &syntax) || syntax.Error() != "syntax error" {
				t.Fatalf("program=%v error=%v; want ordinary syntax error without partial program", program, err)
			}
		})
	}
	// The scanner takes the character after a star with it, so a comment whose
	// closing slash follows an even run of stars does not end there.
	for _, source := range []string{"return 7; /* unfinished", "/*", "/**", "/***/ return 7;", "/* **/ return 7;", "/* x ****/ return 7;"} {
		program, err := NewParser(source).ParseProgram()
		var syntax *ParseError
		if program != nil || !errors.As(err, &syntax) || syntax.Msg != "End of program while in a comment" {
			t.Fatalf("program=%v error=%v; want lexical comment diagnostic", program, err)
		}
		wantLine := 1 + strings.Count(source[:strings.Index(source, "/*")], "\n")
		if syntax.Position.Line != wantLine {
			t.Fatalf("line=%d want %d", syntax.Position.Line, wantLine)
		}
	}
}

func TestBlockCommentDiagnosticLines(t *testing.T) {
	const comment, syntax = "End of program while in a comment", "syntax error"
	type want struct {
		line    int
		message string
	}
	for _, test := range []struct {
		source string
		want   []want
	}{
		{"return 5 /* open", []want{{1, comment}, {1, syntax}}},
		{"return 5;\n/* a\nb", []want{{2, comment}}},
		{"return 5\n/* a\nb", []want{{2, comment}, {2, syntax}}},
		{"return 1 +; /* open", []want{{1, syntax}}},
		{"/* a\nb */ return 1 +;", []want{{1, syntax}}},
		{"return 5\n+ /* a\nb */ 1 + ;\n", []want{{2, syntax}}},
		{"/* a\nb\nc */\nbreak;", []want{{2, "No enclosing loop for `break' statement"}}},
		{"/* a\nb\nc */ return 1 +", []want{{2, syntax}}},
		{"/* a\nb */ return 1\n/* c\nd */ + break;", []want{{2, syntax}}},
	} {
		_, diagnostics := NewParser(test.source).ParseProgramWithDiagnostics(nil)
		var got []want
		for _, diagnostic := range diagnostics {
			got = append(got, want{diagnostic.Position.Line, diagnostic.Msg})
		}
		if !slices.Equal(got, test.want) {
			t.Errorf("%q: diagnostics %v, want %v", test.source, got, test.want)
		}
	}
}

func TestBlockCommentTokenPositions(t *testing.T) {
	source := "/*a\nb*/\n /*c*/ return 7;"
	l := NewLexer(source)
	got := l.NextToken()
	want := ir.Position{Line: 2, Column: 8, Offset: strings.Index(source, "return")}
	if got.Type != TOKEN_RETURN || got.Position != want {
		t.Fatalf("token=%v position=%+v want RETURN at %+v", got.Type, got.Position, want)
	}
	unterminated := NewLexer("\n  /* unfinished").NextToken()
	if unterminated.Type != TOKEN_EOF || unterminated.Position != (ir.Position{Line: 2, Column: 3, Offset: 3}) {
		t.Fatalf("unterminated comment token: %+v", unterminated)
	}
	if next := l.NextToken(); next.Type != TOKEN_INT || next.Value != "7" {
		t.Fatal(next)
	}
	if slash := NewLexer("/").NextToken(); slash.Type != TOKEN_SLASH {
		t.Fatal(slash)
	}
	double := NewLexer("//")
	for range 2 {
		if slash := double.NextToken(); slash.Type != TOKEN_SLASH {
			t.Fatal(slash)
		}
	}
	// An unterminated comment ends the token stream.
	broken := NewLexer("/*")
	if broken.NextToken().Type != TOKEN_EOF || broken.NextToken().Type != TOKEN_EOF {
		t.Fatal("comment error did not reach EOF")
	}
}
