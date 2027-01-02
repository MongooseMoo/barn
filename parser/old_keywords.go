package parser

import (
	"strings"

	"github.com/MongooseMoo/barn/ir"
)

// keywordVersions are the database versions that made these names keywords
// (Toast keywords.gperf). Older sources may use them as ordinary names.
var keywordVersions = map[string]int{"E_FILE": 8, "E_EXEC": 9, "E_INTRPT": 10}

// RenameNewKeywords rewrites source, written for an older language version, so
// that it means the same where its names have become keywords. As Toast does
// (parser.y parse_program), a variable gets underscores until no other variable
// has the name. A property or verb name is quoted, as the decompiler lists it.
// It returns false when there is nothing to rewrite, and the first such name's
// position for the warning.
func RenameNewKeywords(source string, version int) (renamed, first string, at ir.Position, changed bool) {
	if version >= keywordVersions["E_INTRPT"] {
		return source, "", ir.Position{}, false
	}
	type use struct {
		token  Token
		before TokenType
	}
	var uses []use
	names := make(map[string]bool)
	previous := TOKEN_EOF
	for lexer := NewLexer(source); ; {
		token := lexer.NextToken()
		if token.Type == TOKEN_EOF || token.Type == TOKEN_ILLEGAL {
			break
		}
		name := strings.ToUpper(token.Value)
		if token.Type == TOKEN_ERROR_LIT && version < keywordVersions[name] {
			uses = append(uses, use{token, previous})
		}
		if token.Type == TOKEN_IDENTIFIER {
			names[name] = true
		}
		previous = token.Type
	}
	if len(uses) == 0 {
		return source, "", ir.Position{}, false
	}
	var out strings.Builder
	end := 0
	for _, u := range uses {
		start := u.token.Position.Offset
		out.WriteString(source[end:start])
		end = start + len(u.token.Value)
		text := source[start:end]
		switch u.before {
		case TOKEN_DOT, TOKEN_COLON:
			text = `("` + text + `")`
		case TOKEN_DOLLAR:
			// $name is #0.name, and $name() is #0:name().
			before := strings.TrimSuffix(out.String(), "$")
			out.Reset()
			out.WriteString(before)
			if strings.HasPrefix(strings.TrimLeft(source[end:], " \t\n"), "(") {
				text = `#0:("` + text + `")`
			} else {
				text = `#0.("` + text + `")`
			}
		default:
			for ok := true; ok; ok = names[strings.ToUpper(text)] {
				text += "_"
			}
		}
		out.WriteString(text)
	}
	out.WriteString(source[end:])
	return out.String(), uses[0].token.Value, uses[0].token.Position, true
}
