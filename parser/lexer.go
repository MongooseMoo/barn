package parser

import (
	"errors"
	"strings"

	"github.com/MongooseMoo/barn/ir"
)

// ErrNULInSource identifies bytes that canonical MOO source cannot represent.
var ErrNULInSource = errors.New("NUL byte is not representable in MOO source")

// Lexer tokenizes MOO source code
type Lexer struct {
	input        string
	position     int  // current position in input (points to current char)
	readPosition int  // current reading position in input (after current char)
	ch           byte // current char under examination
	line         int
	column       int
	lexicalError *ParseError
	quoteErrors  []*ParseError
	quoteAtEOF   bool
	streamError  *ParseError
	// highByteEnd records that the program text ended at a byte above 127.
	highByteEnd bool
}

// NewLexer creates a new Lexer instance
func NewLexer(input string) *Lexer {
	l := &Lexer{
		input:  input,
		line:   1,
		column: 0,
	}
	l.readChar()
	return l
}

// readChar reads the next character and advances position
func (l *Lexer) readChar() {
	if l.readPosition >= len(l.input) {
		l.ch = 0 // ASCII NUL
	} else {
		l.ch = l.input[l.readPosition]
	}
	l.position = l.readPosition
	l.readPosition++
	l.column++
	if l.ch == '\n' {
		l.line++
		l.column = 0
	}
}

// peekChar returns the next character without advancing
func (l *Lexer) peekChar() byte {
	if l.readPosition >= len(l.input) {
		return 0
	}
	return l.input[l.readPosition]
}

// peekCharN returns the character n positions ahead (1 = peekChar)
func (l *Lexer) peekCharN(n int) byte {
	pos := l.readPosition + n - 1
	if pos >= len(l.input) {
		return 0
	}
	return l.input[pos]
}

// skipWhitespace skips the characters C isspace() accepts in the "C" locale,
// which is what Toast's lexer skips between tokens (parser.y yylex).
func (l *Lexer) skipWhitespace() {
	for l.ch == ' ' || l.ch == '\t' || l.ch == '\n' || l.ch == '\r' || l.ch == '\v' || l.ch == '\f' {
		l.readChar()
	}
}

func (l *Lexer) readNULToken() Token {
	tok := Token{Type: TOKEN_ILLEGAL, Value: ErrNULInSource.Error(),
		Position: ir.Position{Line: l.line, Column: l.column, Offset: l.position}}
	if l.lexicalError == nil {
		l.lexicalError = &ParseError{Position: tok.Position, Msg: tok.Value, Detail: ErrNULInSource}
	}
	l.readChar() // A raw NUL is invalid input, not the end-of-input sentinel.
	return tok
}

// NextToken returns the next token from the input
func (l *Lexer) NextToken() Token {
	var tok Token
	if l.streamError != nil {
		return Token{Type: TOKEN_EOF, Position: l.streamError.Position}
	}

	// Consume whitespace and consecutive block comments to a fixed point.
	// Comments do not nest; a slash followed by anything else remains division.
	for {
		l.skipWhitespace()
		if l.ch != '/' || l.peekChar() != '*' {
			break
		}
		start := ir.Position{Line: l.line, Column: l.column, Offset: l.position}
		l.readChar()
		l.readChar()
		for closed := false; !closed; l.readChar() {
			// Toast's scanner takes the character after a `*' with it, so the
			// second star of a pair never begins the closing `*/'.
			if l.ch == '*' {
				l.readChar()
				if closed = l.ch == '/'; closed {
					// Toast counts only the line breaks between tokens, none
					// in a comment.
					l.line = start.Line
				}
			}
			if l.ch == 0 {
				if l.position < len(l.input) {
					return l.readNULToken()
				}
				return l.stopAtError(start, "End of program while in a comment")
			}
		}
	}

	tok.Position = ir.Position{
		Line:   l.line,
		Column: l.column,
		Offset: l.position,
	}

	// Toast's verb-source reader hands its lexer each byte as a signed char,
	// so a byte above 127 is a negative token, which the parser takes as end
	// of input: the program text ends there (parser.y my_getc and yylex). The
	// end is on the line of that byte, not the phantom line after the source.
	if l.ch >= 0x80 || l.highByteEnd {
		l.highByteEnd = true
		l.ch = 0
		return Token{Type: TOKEN_EOF, Position: tok.Position}
	}

	switch l.ch {
	case 0:
		if l.position < len(l.input) {
			return l.readNULToken()
		}
		tok.Type = TOKEN_EOF
		tok.Value = ""
		// Toast reports unexpected-EOF errors on a phantom final line
		// (numLines+1). Source is joined with "\n" and has no trailing
		// newline, so l.line == numLines here; +1 matches Toast's behavior.
		if !l.quoteAtEOF {
			tok.Position.Line++
		}
	case '(':
		tok.Type = TOKEN_LPAREN
		tok.Value = string(l.ch)
		l.readChar()
	case ')':
		tok.Type = TOKEN_RPAREN
		tok.Value = string(l.ch)
		l.readChar()
	case '{':
		tok.Type = TOKEN_LBRACE
		tok.Value = string(l.ch)
		l.readChar()
	case '}':
		tok.Type = TOKEN_RBRACE
		tok.Value = string(l.ch)
		l.readChar()
	case '[':
		tok.Type = TOKEN_LBRACKET
		tok.Value = string(l.ch)
		l.readChar()
	case ']':
		tok.Type = TOKEN_RBRACKET
		tok.Value = string(l.ch)
		l.readChar()
	case ',':
		tok.Type = TOKEN_COMMA
		tok.Value = string(l.ch)
		l.readChar()
	case ';':
		tok.Type = TOKEN_SEMICOLON
		tok.Value = string(l.ch)
		l.readChar()
	case ':':
		tok.Type = TOKEN_COLON
		tok.Value = string(l.ch)
		l.readChar()
	case '@':
		tok.Type = TOKEN_AT
		tok.Value = string(l.ch)
		l.readChar()
	case '$':
		tok.Type = TOKEN_DOLLAR
		tok.Value = string(l.ch)
		l.readChar()
	case '+':
		tok.Type = TOKEN_PLUS
		tok.Value = string(l.ch)
		l.readChar()
	case '-':
		// Check for -> arrow operator
		if l.peekChar() == '>' {
			tok.Type = TOKEN_ARROW
			tok.Value = "->"
			l.readChar() // skip '-'
			l.readChar() // skip '>'
		} else {
			// Minus operator. MOO has no negative numeric literals: `-5` is
			// unary minus applied to `5`. Never fold a leading `-` into a
			// number, or `1-2` would lex as `1` then `-2` with no operator
			// between them. The parser handles unary/binary minus (B1).
			tok.Type = TOKEN_MINUS
			tok.Value = string(l.ch)
			l.readChar()
		}
	case '*':
		tok.Type = TOKEN_STAR
		tok.Value = string(l.ch)
		l.readChar()
	case '/':
		tok.Type = TOKEN_SLASH
		tok.Value = string(l.ch)
		l.readChar()
	case '%':
		tok.Type = TOKEN_PERCENT
		tok.Value = string(l.ch)
		l.readChar()
	case '^':
		// Check for ^. (bitwise XOR) - but NOT if followed by another dot
		// ^.. should be tokenized as ^ (caret) + .. (range), not ^. + .
		if l.peekChar() == '.' && l.peekCharN(2) != '.' {
			tok.Type = TOKEN_BITXOR
			tok.Value = "^."
			l.readChar()
			l.readChar()
		} else {
			tok.Type = TOKEN_CARET
			tok.Value = string(l.ch)
			l.readChar()
		}
	case '=':
		// Check for == or =>
		if l.peekChar() == '=' {
			tok.Type = TOKEN_EQ
			tok.Value = "=="
			l.readChar()
			l.readChar()
		} else if l.peekChar() == '>' {
			tok.Type = TOKEN_FATARROW
			tok.Value = "=>"
			l.readChar()
			l.readChar()
		} else {
			tok.Type = TOKEN_ASSIGN
			tok.Value = string(l.ch)
			l.readChar()
		}
	case '!':
		// Check for !=
		if l.peekChar() == '=' {
			tok.Type = TOKEN_NE
			tok.Value = "!="
			l.readChar()
			l.readChar()
		} else {
			tok.Type = TOKEN_NOT
			tok.Value = string(l.ch)
			l.readChar()
		}
	case '<':
		// Check for << or <=
		if l.peekChar() == '<' {
			tok.Type = TOKEN_LSHIFT
			tok.Value = "<<"
			l.readChar()
			l.readChar()
		} else if l.peekChar() == '=' {
			tok.Type = TOKEN_LE
			tok.Value = "<="
			l.readChar()
			l.readChar()
		} else {
			tok.Type = TOKEN_LT
			tok.Value = string(l.ch)
			l.readChar()
		}
	case '>':
		// Check for >> or >=
		if l.peekChar() == '>' {
			tok.Type = TOKEN_RSHIFT
			tok.Value = ">>"
			l.readChar()
			l.readChar()
		} else if l.peekChar() == '=' {
			tok.Type = TOKEN_GE
			tok.Value = ">="
			l.readChar()
			l.readChar()
		} else {
			tok.Type = TOKEN_GT
			tok.Value = string(l.ch)
			l.readChar()
		}
	case '&':
		// Check for && or &.
		if l.peekChar() == '&' {
			tok.Type = TOKEN_AND
			tok.Value = "&&"
			l.readChar()
			l.readChar()
		} else if l.peekChar() == '.' {
			tok.Type = TOKEN_BITAND
			tok.Value = "&."
			l.readChar()
			l.readChar()
		} else {
			tok.Type = TOKEN_ILLEGAL
			tok.Value = string(l.ch)
			l.readChar()
		}
	case '|':
		// Check for || or |.
		if l.peekChar() == '|' {
			tok.Type = TOKEN_OR
			tok.Value = "||"
			l.readChar()
			l.readChar()
		} else if l.peekChar() == '.' {
			tok.Type = TOKEN_BITOR
			tok.Value = "|."
			l.readChar()
			l.readChar()
		} else {
			tok.Type = TOKEN_PIPE
			tok.Value = string(l.ch)
			l.readChar()
		}
	case '~':
		tok.Type = TOKEN_BITNOT
		tok.Value = string(l.ch)
		l.readChar()
	case '?':
		tok.Type = TOKEN_QUESTION
		tok.Value = string(l.ch)
		l.readChar()
	case '`':
		tok.Type = TOKEN_BACKTICK
		tok.Value = string(l.ch)
		l.readChar()
	case '\'':
		tok.Type = TOKEN_SQUOTE
		tok.Value = string(l.ch)
		l.readChar()
	case '.':
		if isDigit(l.peekChar()) {
			tok = l.readNumber()
		} else if l.peekChar() == '.' {
			// Check for .. (range operator)
			tok.Type = TOKEN_RANGE
			tok.Value = ".."
			l.readChar()
			l.readChar()
		} else {
			tok.Type = TOKEN_DOT
			tok.Value = string(l.ch)
			l.readChar()
		}
	case '#':
		tok = l.readObjectLiteral()
	case '"':
		tok = l.readString()
	default:
		if isDigit(l.ch) {
			tok = l.readNumber()
		} else if isLetter(l.ch) {
			tok = l.readIdentifier()
		} else {
			tok.Type = TOKEN_ILLEGAL
			tok.Value = string(l.ch)
			l.readChar()
		}
	}

	return tok
}

// readNumber reads an integer or float literal
func (l *Lexer) readNumber() Token {
	tok := Token{
		Position: ir.Position{
			Line:   l.line,
			Column: l.column,
			Offset: l.position,
		},
	}

	start := l.position
	tok.Type = TOKEN_INT
	if l.ch == '.' {
		tok.Type = TOKEN_FLOAT
		l.readChar()
	}
	for isDigit(l.ch) {
		l.readChar()
	}

	if tok.Type == TOKEN_INT && l.ch == '.' && l.peekChar() != '.' {
		tok.Type = TOKEN_FLOAT
		l.readChar() // skip '.'
		for isDigit(l.ch) {
			l.readChar()
		}
	}
	if l.ch == 'e' || l.ch == 'E' {
		tok.Type = TOKEN_FLOAT
		l.readChar()
		if l.ch == '+' || l.ch == '-' {
			l.readChar()
		}
		if !isDigit(l.ch) {
			return l.stopAtError(tok.Position, "Malformed floating-point literal")
		}
		for isDigit(l.ch) {
			l.readChar()
		}
	}

	tok.Value = l.input[start:l.position]
	return tok
}

// readObjectLiteral reads an object literal (#123)
func (l *Lexer) readObjectLiteral() Token {
	tok := Token{
		Type: TOKEN_OBJECT,
		Position: ir.Position{
			Line:   l.line,
			Column: l.column,
			Offset: l.position,
		},
	}

	start := l.position
	l.readChar() // skip '#'

	// Handle negative object IDs
	if l.ch == '-' {
		l.readChar()
	}

	if !isDigit(l.ch) {
		return l.stopAtError(tok.Position, "Malformed object number")
	}
	for isDigit(l.ch) {
		l.readChar()
	}

	tok.Value = l.input[start:l.position]
	return tok
}

// A malformed number or an unfinished comment ends the token stream. The parser
// decides whether the preceding tokens already form a complete program.
func (l *Lexer) stopAtError(pos ir.Position, message string) Token {
	l.streamError = &ParseError{Position: pos, Msg: message}
	return Token{Type: TOKEN_EOF, Position: pos}
}

// readIdentifier reads an identifier or keyword
func (l *Lexer) readIdentifier() Token {
	tok := Token{
		Position: ir.Position{
			Line:   l.line,
			Column: l.column,
			Offset: l.position,
		},
	}

	start := l.position

	// Read identifier characters
	for isLetter(l.ch) || isDigit(l.ch) {
		l.readChar()
	}

	tok.Value = l.input[start:l.position]
	// Error names are keywords too: Toast matches the whole identifier against
	// its keyword table in any letter case, so `e_type' is E_TYPE while
	// `E_IN3ARG' and `E_TYPEx' are ordinary variables.
	if strings.HasPrefix(tok.Value, "E_") || strings.HasPrefix(tok.Value, "e_") {
		if upper := strings.ToUpper(tok.Value); isErrorName(upper) {
			tok.Type = TOKEN_ERROR_LIT
			tok.Value = upper
			return tok
		}
	}
	// Keywords match in any letter case, as in Toast's keyword table
	// (`IF', `Return' and `ANY' are keywords, never variables).
	tok.Type = identifierKeyword(tok.Value)

	return tok
}

// isLetter reports whether ch is an ASCII letter or underscore, the bytes C
// isalpha() accepts in the "C" locale plus `_' (Toast parser.y yylex).
func isLetter(ch byte) bool {
	return ('a' <= ch && ch <= 'z') || ('A' <= ch && ch <= 'Z') || ch == '_'
}

// isDigit returns true if the character is a digit
func isDigit(ch byte) bool {
	return '0' <= ch && ch <= '9'
}
