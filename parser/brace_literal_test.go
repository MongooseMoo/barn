package parser

import "testing"

const literalBraceSource = `{"long literal", "another literal", 3, "four", "five", "six"}`

func TestLiteralBrace(t *testing.T) {
	p := NewParser(literalBraceSource)
	if p.optionalScatterAhead() || p.scannedBracesEnd != 0 {
		t.Fatal("literal triggered a speculative scan")
	}
	if !NewParser(`{1, ?a} = {};`).optionalScatterAhead() {
		t.Fatal("invalid first item must retain scatter diagnostics")
	}
	p = NewParser(`{1, ({?x} = {})}`)
	if p.optionalScatterAhead() {
		t.Fatal("outer list misclassified as a scatter")
	}
	for p.current.Type != TOKEN_EOF && p.peek.Type != TOKEN_QUESTION {
		p.nextToken()
	}
	if !p.optionalScatterAhead() {
		t.Fatal("missed nested optional target")
	}
	l := NewLexer("\"abc\"\nReTuRn ENDWHILE continued")
	l.NextToken()
	if tok := l.NextToken(); tok.Type != TOKEN_RETURN || tok.Position.Line != 2 || tok.Position.Column != 1 || tok.Position.Offset != 6 {
		t.Fatal(tok)
	}
	if l.NextToken().Type != TOKEN_ENDWHILE || l.NextToken().Type != TOKEN_IDENTIFIER {
		t.Fatal("keyword classification")
	}
}

func BenchmarkLiteralBrace(b *testing.B) {
	for b.Loop() {
		p := NewParser(literalBraceSource)
		if _, err := p.ParseExpression(PREC_LOWEST); err != nil {
			b.Fatal(err)
		}
	}
}
