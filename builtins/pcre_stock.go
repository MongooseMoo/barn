package builtins

import (
	"strings"

	"github.com/go-regexp/pcre2"
)

// stockPCRE translates only syntax whose interpretation changed after
// PCRE2 10.42. Positions in inserted are offsets in the compiled spelling.
// The caller keeps the original pattern as the cache key.
func stockPCRE(pattern string, options uint32) (string, []int) {
	if !strings.Contains(pattern, "{") {
		return pattern, nil
	}
	var out strings.Builder
	var inserted []int
	last := 0
	class, quoted := false, false
	extended := options&pcre2.PCRE2_EXTENDED != 0
	var scopes []bool
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		if quoted {
			if strings.HasPrefix(pattern[i:], `\E`) {
				quoted = false
				i++
			}
			continue
		}
		if c == '\\' && i+1 < len(pattern) {
			i++
			kind := pattern[i]
			if kind == 'Q' {
				quoted = true
			}
			// The opening brace is part of the escape itself.
			if i+1 < len(pattern) && pattern[i+1] == '{' && strings.IndexByte("xogkNpPu", kind) >= 0 {
				i++
			}
			continue
		}
		if class {
			if c == ']' {
				class = false
			}
			continue
		}
		switch c {
		case '[':
			class = true
			if i+1 < len(pattern) && pattern[i+1] == '^' {
				i++
			}
			if i+1 < len(pattern) && pattern[i+1] == ']' {
				i++
			}
		case '#':
			if extended {
				end := strings.IndexByte(pattern[i:], '\n')
				if end < 0 {
					i = len(pattern)
				} else {
					i += end
				}
			}
		case '(':
			if strings.HasPrefix(pattern[i:], "(?#") {
				end := strings.IndexByte(pattern[i:], ')')
				if end < 0 {
					i = len(pattern)
				} else {
					i += end
				}
				continue
			}
			old := extended
			if strings.HasPrefix(pattern[i:], "(?") {
				enable := true
				j := i + 2
				for ; j < len(pattern) && strings.IndexByte("imsxnJU^-", pattern[j]) >= 0; j++ {
					switch pattern[j] {
					case '^':
						extended = false
					case '-':
						enable = false
					case 'x':
						extended = enable
					}
				}
				if j < len(pattern) && pattern[j] == ')' {
					i = j
					continue
				}
			}
			scopes = append(scopes, old)
		case ')':
			if n := len(scopes); n > 0 {
				extended = scopes[n-1]
				scopes = scopes[:n-1]
			}
		case '{':
			if !newPCRECount(pattern[i+1:]) {
				continue
			}
			out.WriteString(pattern[last:i])
			inserted = append(inserted, out.Len())
			out.WriteByte('\\')
			last = i
		}
	}
	if last == 0 {
		return pattern, nil
	}
	out.WriteString(pattern[last:])
	return out.String(), inserted
}

// Later versions admit spaces and tabs around counts, or a missing
// minimum. Keep every other spelling, including leading zeroes, native.
func newPCRECount(rest string) bool {
	spaced, comma, minimum, maximum := false, false, false, false
	for i := 0; i < len(rest); i++ {
		switch c := rest[i]; {
		case c == ' ' || c == '\t':
			spaced = true
		case c >= '0' && c <= '9':
			if comma {
				maximum = true
			} else {
				minimum = true
			}
		case c == ',' && !comma:
			comma = true
		case c == '}':
			return (minimum || maximum) && (spaced || !minimum)
		default:
			return false
		}
	}
	return false
}
