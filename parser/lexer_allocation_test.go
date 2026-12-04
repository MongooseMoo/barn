package parser

import (
	"strings"
	"testing"
	"unsafe"
)

func TestLexerStringLiteralOwnsDecodedBytes(t *testing.T) {
	input := `"short"` + strings.Repeat(" ", 4096)
	token := NewLexer(input).NextToken()
	if token.Type != TOKEN_STRING || token.Literal != "short" || token.Value != `"short"` {
		t.Fatalf("string token = %+v", token)
	}
	if unsafe.StringData(token.Literal) == unsafe.StringData(input[1:]) {
		t.Fatal("decoded literal shares the full input allocation")
	}
}

func TestLexerStringLiteralKeepsRawAndDecodedText(t *testing.T) {
	for _, test := range []struct{ input, decoded string }{
		{`""`, ""},
		{`"é λ"`, "é λ"},
		{`"prefix\"q\\\n"`, `prefix"q\n`},
	} {
		lexer := NewLexer(test.input + ";")
		token, next := lexer.NextToken(), lexer.NextToken()
		if token.Type != TOKEN_STRING || token.Value != test.input || token.Literal != test.decoded {
			t.Errorf("input %q: got %+v, want decoded %q", test.input, token, test.decoded)
		}
		if next.Type != TOKEN_SEMICOLON || next.Position.Offset != len(test.input) {
			t.Errorf("input %q: next = %+v, want semicolon at %d", test.input, next, len(test.input))
		}
	}
}

func BenchmarkLexerTokenAllocation(b *testing.B) {
	for _, test := range []struct {
		name, input string
		kind        TokenType
	}{
		{"identifier", "lowercase_identifier", TOKEN_IDENTIFIER},
		{"literal", `"` + strings.Repeat("example text ", 8) + `"`, TOKEN_STRING},
		{"escaped", `"` + strings.Repeat(`example \"text\" `, 8) + `"`, TOKEN_STRING},
	} {
		b.Run(test.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if token := NewLexer(test.input).NextToken(); token.Type != test.kind {
					b.Fatalf("token type = %v, want %v", token.Type, test.kind)
				}
			}
		})
	}
}
