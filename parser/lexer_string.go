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
		// IndexAny ruled out newlines through the closing quote.
		l.readPosition += end
		l.column += end
		l.readChar()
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
			l.quoteErrors = append(l.quoteErrors, &ParseError{Position: tok.Position, Msg: "Missing quote"})
			// At EOF the string consumes Toast's implicit final newline.
			l.quoteAtEOF = l.ch == 0
			break
		}
		decoded = append(decoded, l.ch)
		l.readChar()
	}
	if l.ch == '"' {
		l.readChar()
	}

	tok.Value = l.input[start:l.position] // Store the full quoted string
	tok.Literal = string(decoded)
	if l.ch == '\n' {
		// Toast consumes this newline while reading the string, before its
		// whitespace scanner can count it toward the diagnostic line.
		l.line--
		l.readChar()
	}
	return tok
}
