package builtins

import (
	"bytes"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// stripJSONComments replaces complete comments outside strings with whitespace.
func stripJSONComments(s string) string {
	if !strings.Contains(s, "//") && !strings.Contains(s, "/*") {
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
			escape := raw[1]
			raw = raw[2:]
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
				r := jsonEscapeRune(raw[:4])
				raw = raw[4:]
				if r >= 0xD800 && r <= 0xDBFF && len(raw) >= 6 && raw[0] == '\\' && raw[1] == 'u' {
					if pair := utf16.DecodeRune(r, jsonEscapeRune(raw[2:6])); pair != utf8.RuneError {
						r = pair
						raw = raw[6:]
					}
				}
				var buf [utf8.UTFMax]byte
				for _, b := range utf8.AppendRune(buf[:0], r) {
					const hex = "0123456789ABCDEF"
					out.WriteByte('~')
					out.WriteByte(hex[b>>4])
					out.WriteByte(hex[b&15])
				}
			default:
				out.WriteByte(escape)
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

func jsonEscapeRune(raw []byte) rune {
	var r rune
	for _, digit := range raw {
		value, _ := hexDigit(digit)
		r = r<<4 | rune(value)
	}
	return r
}
