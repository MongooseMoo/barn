package builtins

import (
	"bytes"
	"strings"
	"unicode/utf8"
)

// normalizeJSONSpace replaces what only Toast's lexer (yajl_lex.c) skips
// between tokens, complete comments and the vertical tab and form feed, with
// spaces.
func normalizeJSONSpace(s string) string {
	if !strings.Contains(s, "//") && !strings.Contains(s, "/*") &&
		strings.IndexByte(s, '\v') < 0 && strings.IndexByte(s, '\f') < 0 {
		return s
	}

	var out strings.Builder
	var quoted bool
	start := 0
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '"':
			quoted = !quoted
		case quoted && s[i] == '\\':
			i++
		case !quoted && (s[i] == '\v' || s[i] == '\f'):
			out.WriteString(s[start:i])
			out.WriteByte(' ')
			start = i + 1
		case !quoted && s[i] == '/' && i+1 < len(s):
			body := s[i+2:]
			var end int
			switch s[i+1] {
			case '/':
				end = strings.IndexByte(body, '\n')
				if end >= 0 {
					end++
				}
			case '*':
				end = strings.Index(body, "*/")
				if end >= 0 {
					end += 2
				}
			default:
				continue
			}
			if end < 0 {
				out.WriteString(s[start:])
				return out.String()
			}
			out.WriteString(s[start:i])
			out.WriteByte(' ')
			start = i + 2 + end
			i = start - 1
		}
	}
	if start == 0 {
		return s
	}
	out.WriteString(s[start:])
	return out.String()
}

// decodeMOOJSONString takes validated JSON string contents. Literal bytes
// pass through, and unicode escapes produce MOO binary UTF-8 bytes.
func decodeMOOJSONString(raw []byte, limit int) (string, bool) {
	if bytes.IndexByte(raw, '\\') < 0 && utf8.Valid(raw) {
		if limit > 0 && len(raw) > limit {
			return "", false
		}
		return string(raw), true
	}

	var out strings.Builder
	capacity := len(raw)
	if limit > 0 {
		capacity = min(capacity, limit)
	}
	out.Grow(capacity)
	for len(raw) > 0 {
		b := raw[0]
		switch {
		case b == '\\':
			escape := byte('"') // the closing quote, after a skipped backslash
			if len(raw) > 1 {
				escape = raw[1]
			}
			raw = raw[min(2, len(raw)):]
			switch escape {
			case 'b':
				out.WriteString("~08")
			case 'f':
				out.WriteString("~0C")
			case 'n':
				out.WriteString("~0A")
			case 'r':
				out.WriteString("~0D")
			case 't':
				out.WriteByte('\t')
			case 'u':
				r := jsonEscapeRune(raw)
				raw = raw[min(4, len(raw)):]
				if r >= 0xD800 && r <= 0xDBFF {
					if !bytes.HasPrefix(raw, []byte(`\u`)) {
						// Toast writes "?" for the unpaired half and skips
						// the character after it, even a backslash.
						out.WriteByte('?')
						_, width := utf8.DecodeRune(raw)
						raw = raw[width:]
						break
					}
					// Toast pairs it with any escape, by its low ten bits.
					r = 0x10000 + (r&0x3FF)<<10 | jsonEscapeRune(raw[2:])&0x3FF
					raw = raw[min(6, len(raw)):]
				}
				var buf [utf8.UTFMax]byte
				for _, b := range appendCodePoint(buf[:0], r) {
					const hex = "0123456789ABCDEF"
					out.WriteByte('~')
					out.WriteByte(hex[b>>4])
					out.WriteByte(hex[b&15])
				}
			case '"', '\\', '/':
				out.WriteByte(escape)
			default:
				out.WriteByte('?') // only after a skipped backslash
			}
		case b < utf8.RuneSelf:
			out.WriteByte(b)
			raw = raw[1:]
		default:
			r, width := utf8.DecodeRune(raw)
			if r == utf8.RuneError && width == 1 {
				out.WriteString("~EF~BF~BD")
			} else {
				out.Write(raw[:width])
			}
			raw = raw[width:]
		}
		if limit > 0 && out.Len() > limit {
			return "", false
		}
	}
	return out.String(), true
}

// appendCodePoint is utf8.AppendRune, except that a surrogate half is encoded
// like any other code point, as Toast encodes one.
func appendCodePoint(dst []byte, r rune) []byte {
	if r >= 0xD800 && r <= 0xDFFF {
		return append(dst, 0xE0|byte(r>>12), 0x80|byte(r>>6)&0x3F, 0x80|byte(r)&0x3F)
	}
	return utf8.AppendRune(dst, r)
}

// jsonEscapeRune reads the four hex digits at the start of raw.
func jsonEscapeRune(raw []byte) rune {
	var r rune
	for _, digit := range raw[:min(4, len(raw))] {
		value, _ := hexDigit(digit)
		r = r<<4 | rune(value)
	}
	return r
}
