package builtins

import (
	"regexp/syntax"
	"strings"

	"github.com/go-regexp/pcre2"
)

// compileStockPCRE keeps the original spelling for cache keys and errors
// and returns the compiled spelling for derived search plans.
func compileStockPCRE(pattern string, options uint32) (string, *pcre2.Code, *pcreCompileError) {
	if !strings.ContainsAny(pattern, "{(") {
		return compilePCRESource(pattern, options, nil)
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
			if !class && (kind == 'g' || kind == 'k') && i+1 < len(pattern) && pattern[i+1] == '{' {
				if err := stockReferenceError(pattern, i+2, kind); err != nil {
					return "", nil, err
				}
			}
			if kind == 'Q' {
				quoted = true
			}
			// The opening brace is part of the escape itself.
			if i+1 < len(pattern) && pattern[i+1] == '{' && strings.IndexByte("xogkNpPu", kind) >= 0 {
				i++
				// Both escape forms require contiguous digits. Stop at
				// the first non-digit so the compiler still diagnoses
				// other malformed escapes at their native offsets.
				if kind == 'x' || kind == 'o' {
					for j := i + 1; j < len(pattern); j++ {
						digit := pattern[j]
						if digit == ' ' || digit == '\t' {
							rc := pcre2.PCRE2_ERROR_INVALID_HEXADECIMAL
							if kind == 'o' {
								rc = pcre2.PCRE2_ERROR_INVALID_OCTAL
							}
							return "", nil, &pcreCompileError{rc, uint64(j)}
						}
						if kind == 'x' && !isHexDigit(digit) || kind == 'o' && (digit < '0' || digit > '7') {
							break
						}
					}
				}
			}
			continue
		}
		if class {
			// A POSIX named class has its own terminator inside the
			// surrounding bracket expression. Leave validation to PCRE.
			if c == '[' && strings.HasPrefix(pattern[i:], "[:") {
				if n := strings.IndexAny(pattern[i+2:], "[:]"); n >= 0 && strings.HasPrefix(pattern[i+2+n:], ":]") {
					i += n + 3
				}
			} else if c == ']' {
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
			// All three named capture spellings use the same limit
			// in 8-bit code units, even with UTF mode enabled.
			var start int
			switch {
			case strings.HasPrefix(pattern[i:], "(?P<"):
				start = i + 4
			case strings.HasPrefix(pattern[i:], "(?<"), strings.HasPrefix(pattern[i:], "(?'"):
				start = i + 3
			}
			if start != 0 {
				end := start
				for end < len(pattern) {
					c := pattern[end]
					if c < 128 && !syntax.IsWordChar(rune(c)) {
						break
					}
					end++
				}
				if end-start > 32 {
					return "", nil, &pcreCompileError{pcre2.PCRE2_ERROR_SUBPATTERN_NAME_TOO_LONG, uint64(end)}
				}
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
				// The ASCII restrictions and restricted caseless mode
				// were added after 10.42. Check only the option list,
				// including flags following a minus or reset.
				if j < len(pattern) && (pattern[j] == 'a' || pattern[j] == 'r') {
					return "", nil, &pcreCompileError{pcre2.PCRE2_ERROR_INVALID_AFTER_PARENS_QUERY, uint64(j)}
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
	if last != 0 {
		out.WriteString(pattern[last:])
		pattern = out.String()
	}
	return compilePCRESource(pattern, options, inserted)
}

// Stock PCRE distinguishes a missing name from a number with a
// malformed terminator. Neither production skips horizontal space.
func stockReferenceError(pattern string, start int, kind byte) *pcreCompileError {
	if start == len(pattern) {
		return nil
	}
	numeric := kind == 'g' && (isDigitByte(pattern[start]) || pattern[start] == '+' || pattern[start] == '-')
	for i := start; i < len(pattern); i++ {
		c := pattern[i]
		if c == ' ' || c == '\t' {
			if i == start {
				return &pcreCompileError{pcre2.PCRE2_ERROR_SUBPATTERN_NAME_EXPECTED, uint64(i)}
			}
			if numeric {
				return &pcreCompileError{pcre2.PCRE2_ERROR_BACKSLASH_G_SYNTAX, uint64(start - 1)}
			}
			return &pcreCompileError{pcre2.PCRE2_ERROR_MISSING_NAME_TERMINATOR, uint64(i)}
		}
		if i == start && numeric && (c == '-' || c == '+') {
			continue
		}
		if numeric && !isDigitByte(c) || c < 128 && !syntax.IsWordChar(rune(c)) {
			break
		}
	}
	return nil
}

// inserted contains positions in the compiled spelling. Map failures
// back to the caller's byte offsets before caching the diagnostic.
func compilePCRESource(pattern string, options uint32, inserted []int) (string, *pcre2.Code, *pcreCompileError) {
	cc := pcre2.NewCompileContext()
	// Stock PCRE2 10.42 predates variable lookbehind.
	cc.SetMaxVarlookbehind(0)
	code, rc, offset := pcre2.Compile([]byte(pattern), options, cc)
	if code != nil {
		return pattern, code, nil
	}
	for j := len(inserted) - 1; j >= 0; j-- {
		if uint64(inserted[j]) < offset {
			offset--
		}
	}
	if rc == pcreLookbehindBranchLen {
		rc = pcreLookbehindNotFixed
	}
	return "", nil, &pcreCompileError{rc, offset}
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
