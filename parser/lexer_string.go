package parser

import (
	"strings"

	"github.com/MongooseMoo/barn/ir"
)

// readString reads a string literal using MOO escape semantics:
// backslash strips itself and leaves the next character literal.
// e.g. "\n" -> "n", "\t" -> "t", "\\\"" -> "\"".
func (l *Lexer) readString() Token {
	tok := Token{
		Type: TOKEN_STRING,
		Position: ir.Position{
			Line:   l.line,
			Column: l.column,
			Offset: l.position,
		},
	}

	start := l.position
	l.readChar() // skip opening "
	content := l.input[l.position:]
	if end := strings.IndexAny(content, "\"\\\n\x00"); end >= 0 && content[end] == '"' {
		// The parsed literal can outlive this lexer and the joined source.
		tok.Literal = strings.Clone(content[:end])
		for range end + 1 {
			l.readChar()
		}
		tok.Value = l.input[start:l.position]
		return tok
	}

	var decoded []byte
	for l.ch != '"' {
		if l.ch == '\\' {
			l.readChar() // skip backslash
		}
		if l.ch == 0 && l.position < len(l.input) {
			return l.readNULToken()
		}
		if l.ch == '\n' || l.ch == 0 {
			tok.Type = TOKEN_ILLEGAL
			tok.Value = "Missing quote"
			if l.lexicalError == nil {
				l.lexicalError = &ParseError{Position: tok.Position, Msg: tok.Value}
			}
			return tok
		}
		decoded = append(decoded, l.ch)
		l.readChar()
	}
	l.readChar() // skip closing "

	tok.Value = l.input[start:l.position] // Store the full quoted string
	tok.Literal = string(decoded)
	return tok
}
