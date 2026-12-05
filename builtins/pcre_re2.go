package builtins

import (
	"regexp"
	"regexp/syntax"
	"strings"
)

// Go's regexp runs in linear time on the subject's bytes, with no []rune copy
// and no per-match group objects, where regexp2 decodes the subject to runes
// and backtracks. pcre_match uses it for a pattern that means the same thing
// in both engines on an ASCII subject:
//
//   - re2: the whole pattern, when it uses only syntax with identical meaning
//     in Go's regexp and in regexp2's RE2 mode: ASCII literals, escaped
//     punctuation, \t \n \r \f, the ASCII classes \d \w \s and their
//     negations, \b \B, . ^ $, bracket classes without nested '[', capturing
//     and (?:) groups, alternation, and greedy or lazy quantifiers. regexp2's
//     RE2 mode defines \d \w \s as Go does (ECMA digit and word classes,
//     RE2SpaceClass, regexp2 syntax/charclass.go), and both choose the match a
//     backtracking engine would choose (leftmost-first). The translator
//     expands PCRE whitespace classes to include vertical tab.
//   - prefilter: when the pattern also has lookaround, the same pattern with
//     every lookaround removed. A zero-width assertion only rejects matches,
//     so the relaxed pattern matches wherever the original does, and a subject
//     it cannot match yields no matches without running regexp2.
//
// Two differences are handled at match time rather than here. Go's $ matches
// only at the end of the text, regexp2's also before a final newline, so a
// pattern with $ uses Go only on a subject without a newline. regexp2 searching
// from an offset still sees the text before it, which ^, \b and \B look at, so
// a pattern with those uses Go only for the search from the start of the
// subject.

// pcreRE2Form is a PCRE pattern spelled for Go's regexp.
type pcreRE2Form struct {
	pattern    string
	contextual bool // has ^, \b or \B
	dollar     bool // has $
	lookaround bool // lookaround was removed
}

// pcreRE2Translate returns pattern spelled for Go's regexp, or ok false when
// the pattern uses syntax outside the shared subset. With dropLookaround,
// lookaround assertions are removed instead of refused.
func pcreRE2Translate(pattern string, dropLookaround bool) (form pcreRE2Form, ok bool) {
	var out strings.Builder
	out.Grow(len(pattern))
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch {
		case c < 0x20 || c > 0x7e:
			return form, false
		case c == '\\':
			if i+1 >= len(pattern) {
				return form, false
			}
			e := pattern[i+1]
			switch {
			case e == 'b' || e == 'B':
				form.contextual = true
			case e == 's' || e == 'S':
				out.WriteString(pcreWhitespace(e, false))
				i++
				continue
			case !pcreRE2Escape(e):
				return form, false
			}
			out.WriteString(pattern[i : i+2])
			i++
		case c == '[':
			end, ok := pcreRE2Class(pattern, i, &out)
			if !ok {
				return form, false
			}
			i = end
		case c == '(':
			rest := pattern[i+1:]
			if !strings.HasPrefix(rest, "?") {
				out.WriteByte('(')
				continue
			}
			if strings.HasPrefix(rest, "?:") {
				out.WriteString("(?:")
				i += 2
				continue
			}
			look := strings.HasPrefix(rest, "?=") || strings.HasPrefix(rest, "?!") ||
				strings.HasPrefix(rest, "?<=") || strings.HasPrefix(rest, "?<!")
			if !look || !dropLookaround {
				return form, false
			}
			end, ok := pcreRE2GroupEnd(pattern, i)
			if !ok {
				return form, false
			}
			if end+1 < len(pattern) && strings.IndexByte("*+?{", pattern[end+1]) >= 0 {
				// The quantifier would apply to the previous atom instead.
				return form, false
			}
			form.lookaround = true
			i = end
		case c == '*' || c == '+' || c == '?':
			if i+1 < len(pattern) && pattern[i+1] == '+' {
				return form, false // possessive
			}
			out.WriteByte(c)
		case c == '{':
			end, ok := pcreRE2Repeat(pattern, i)
			if !ok {
				return form, false
			}
			if end+1 < len(pattern) && pattern[end+1] == '+' {
				return form, false // possessive
			}
			out.WriteString(pattern[i : end+1])
			i = end
		case c == '^':
			form.contextual = true
			out.WriteByte(c)
		case c == '$':
			form.dollar = true
			out.WriteByte(c)
		default:
			out.WriteByte(c)
		}
	}
	form.pattern = out.String()
	return form, true
}

// pcreRE2Escape reports whether \e means the same in both engines outside a
// bracket class, apart from \b and \B.
func pcreRE2Escape(e byte) bool {
	switch e {
	case 'd', 'D', 'w', 'W', 's', 'S', 't', 'n', 'r', 'f':
		return true
	}
	// Go accepts an escaped punctuation character as itself; so does regexp2.
	return e >= '!' && e <= '/' || e >= ':' && e <= '@' || e >= '[' && e <= '`' || e >= '{' && e <= '~'
}

// pcreRE2Class returns the index of the ']' closing the bracket class at
// pattern[start]. It refuses a leading ']', a nested '[' (POSIX classes and
// regexp2's class subtraction), \b and \B (backspace in a class), and any
// escape outside the shared subset.
func pcreRE2Class(pattern string, start int, out *strings.Builder) (int, bool) {
	i := start + 1
	last := start
	if i < len(pattern) && pattern[i] == '^' {
		i++
	}
	if i < len(pattern) && pattern[i] == ']' {
		return 0, false
	}
	for ; i < len(pattern); i++ {
		c := pattern[i]
		switch {
		case c < 0x20 || c > 0x7e || c == '[':
			return 0, false
		case c == '\\':
			if i+1 >= len(pattern) || !pcreRE2Escape(pattern[i+1]) {
				return 0, false
			}
			if e := pattern[i+1]; e == 's' || e == 'S' {
				out.WriteString(pattern[last:i])
				out.WriteString(pcreWhitespace(e, true))
				last = i + 2
			}
			i++
		case c == ']':
			out.WriteString(pattern[last : i+1])
			return i, true
		}
	}
	return 0, false
}

// pcreRE2GroupEnd returns the index of the ')' closing the group opened at
// pattern[start], skipping escapes and bracket classes. A lookaround with
// \G cannot be dropped because it depends on the original search offset.
func pcreRE2GroupEnd(pattern string, start int) (int, bool) {
	depth := 0
	for i := start; i < len(pattern); i++ {
		switch pattern[i] {
		case '\\':
			if i+1 < len(pattern) && pattern[i+1] == 'G' {
				return 0, false
			}
			i++
		case '[':
			i = skipPCREClass(pattern, i, nil, nil)
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i, true
			}
		}
	}
	return 0, false
}

// pcreRE2Repeat returns the index of the '}' ending a {n}, {n,} or {n,m}
// quantifier at pattern[start]. Any other '{' is refused: the engines differ
// on which malformed counts are literal text.
func pcreRE2Repeat(pattern string, start int) (int, bool) {
	i := start + 1
	digits := func() bool {
		from := i
		for i < len(pattern) && pattern[i] >= '0' && pattern[i] <= '9' {
			i++
		}
		return i > from
	}
	if !digits() {
		return 0, false
	}
	if i < len(pattern) && pattern[i] == ',' {
		i++
		digits()
	}
	if i < len(pattern) && pattern[i] == '}' {
		return i, true
	}
	return 0, false
}

// pcreRE2EmptyLoop reports whether re repeats a subexpression that can match
// the empty string. The engines leave such a loop differently: regexp2, like
// PCRE, runs a further empty iteration ((a*)* on "a" gives group 1 "" at 2,
// where Go keeps "a"), and on (?:x?|y)* it can stop the overall match where Go
// continues.
func pcreRE2EmptyLoop(re *syntax.Regexp) bool {
	switch re.Op {
	case syntax.OpStar, syntax.OpPlus, syntax.OpQuest, syntax.OpRepeat:
		if pcreRE2Nullable(re.Sub[0]) {
			return true
		}
	}
	for _, sub := range re.Sub {
		if pcreRE2EmptyLoop(sub) {
			return true
		}
	}
	return false
}

// pcreRE2Nullable reports whether re can match the empty string.
func pcreRE2Nullable(re *syntax.Regexp) bool {
	switch re.Op {
	case syntax.OpEmptyMatch, syntax.OpBeginLine, syntax.OpEndLine, syntax.OpBeginText,
		syntax.OpEndText, syntax.OpWordBoundary, syntax.OpNoWordBoundary,
		syntax.OpStar, syntax.OpQuest:
		return true
	case syntax.OpCapture, syntax.OpPlus:
		return pcreRE2Nullable(re.Sub[0])
	case syntax.OpRepeat:
		return re.Min == 0 || pcreRE2Nullable(re.Sub[0])
	case syntax.OpConcat:
		for _, sub := range re.Sub {
			if !pcreRE2Nullable(sub) {
				return false
			}
		}
		return true
	case syntax.OpAlternate:
		for _, sub := range re.Sub {
			if pcreRE2Nullable(sub) {
				return true
			}
		}
		return false
	}
	return false // literals, classes, any-char, no-match
}

// compilePCRERE2 sets p's Go regexp fast path or prefilter for pattern.
func compilePCRERE2(p *pcrePattern, pattern string, caseSensitive bool) {
	prefix := ""
	if !caseSensitive {
		prefix = "(?i)"
	}
	if form, ok := pcreRE2Translate(pattern, false); ok {
		parsed, err := syntax.Parse(prefix+form.pattern, syntax.Perl)
		if err != nil || pcreRE2EmptyLoop(parsed) {
			return
		}
		if re, err := regexp.Compile(prefix + form.pattern); err == nil && re.NumSubexp() == len(p.groups) {
			p.re2, p.re2Contextual, p.re2Dollar = re, form.contextual, form.dollar
			p.re2Nullable = pcreRE2Nullable(parsed)
			if !form.contextual {
				if lead, ok := pcreRE2LeadingLiteral(parsed); ok {
					p.re2Prefix = lead
				}
			}
			if lits, ok := pcreRE2RequiredLiterals(parsed); ok && len(lits) <= 4 {
				p.re2Literals = lits
			}
		}
		return
	}
	if form, ok := pcreRE2Translate(pattern, true); ok && form.lookaround {
		if re, err := regexp.Compile(prefix + form.pattern); err == nil {
			p.prefilter, p.prefilterDollar = re, form.dollar
			if parsed, err := syntax.Parse(prefix+form.pattern, syntax.Perl); err == nil {
				p.prefilterLiterals, _ = pcreRE2RequiredLiterals(parsed)
			}
		}
	}
}

// pcreLiteral is a string every match contains; fold means ASCII letters
// match either case, and s is then lower case.
type pcreLiteral struct {
	s    string
	fold bool
}

// pcreRE2ExactLiteral returns the literal string if every match of re is
// exactly that ASCII literal (ignoring empty-match wrappers), or ok false.
func pcreRE2ExactLiteral(re *syntax.Regexp) (pcreLiteral, bool) {
	switch re.Op {
	case syntax.OpLiteral:
		if len(re.Rune) == 0 {
			return pcreLiteral{}, false
		}
		s := string(re.Rune)
		for i := 0; i < len(s); i++ {
			if s[i] >= 0x80 {
				return pcreLiteral{}, false
			}
		}
		fold := re.Flags&syntax.FoldCase != 0
		if fold {
			s = strings.ToLower(s)
		}
		return pcreLiteral{s: s, fold: fold}, true
	case syntax.OpCapture:
		return pcreRE2ExactLiteral(re.Sub[0])
	case syntax.OpConcat:
		var out pcreLiteral
		for _, sub := range re.Sub {
			if sub.Op == syntax.OpEmptyMatch {
				continue
			}
			lit, ok := pcreRE2ExactLiteral(sub)
			if !ok {
				return pcreLiteral{}, false
			}
			if len(out.s) == 0 {
				out = lit
			} else if out.fold == lit.fold {
				out.s += lit.s
			} else {
				return pcreLiteral{}, false
			}
		}
		return out, len(out.s) > 0
	}
	return pcreLiteral{}, false
}

// pcreRE2LeadingLiteral returns an ASCII literal that every match of re must
// begin with, or ok false when none is guaranteed.
func pcreRE2LeadingLiteral(re *syntax.Regexp) (pcreLiteral, bool) {
	switch re.Op {
	case syntax.OpLiteral:
		return pcreRE2ExactLiteral(re)
	case syntax.OpCapture, syntax.OpPlus:
		return pcreRE2LeadingLiteral(re.Sub[0])
	case syntax.OpRepeat:
		if re.Min >= 1 {
			return pcreRE2LeadingLiteral(re.Sub[0])
		}
	case syntax.OpConcat:
		var out pcreLiteral
		for _, sub := range re.Sub {
			if sub.Op == syntax.OpEmptyMatch {
				continue
			}
			if exact, ok := pcreRE2ExactLiteral(sub); ok {
				if len(out.s) == 0 {
					out = exact
					continue
				}
				if out.fold == exact.fold {
					out.s += exact.s
					continue
				}
				break
			}
			if lead, ok := pcreRE2LeadingLiteral(sub); ok {
				if len(out.s) == 0 {
					out = lead
				} else if out.fold == lead.fold {
					out.s += lead.s
				}
			}
			break
		}
		return out, len(out.s) > 0
	}
	return pcreLiteral{}, false
}

// pcreRE2RequiredLiterals returns literals one of which every match of re
// contains, or ok false when it finds none.
func pcreRE2RequiredLiterals(re *syntax.Regexp) (lits []pcreLiteral, ok bool) {
	switch re.Op {
	case syntax.OpLiteral:
		s := string(re.Rune)
		for i := 0; i < len(s); i++ {
			if s[i] >= 0x80 {
				return nil, false
			}
		}
		fold := re.Flags&syntax.FoldCase != 0
		if fold {
			s = strings.ToLower(s)
		}
		return []pcreLiteral{{s: s, fold: fold}}, true
	case syntax.OpCapture, syntax.OpPlus:
		return pcreRE2RequiredLiterals(re.Sub[0])
	case syntax.OpRepeat:
		if re.Min >= 1 {
			return pcreRE2RequiredLiterals(re.Sub[0])
		}
	case syntax.OpConcat:
		// Prefer the child whose shortest literal is longest.
		best := -1
		for _, sub := range re.Sub {
			if l, ok := pcreRE2RequiredLiterals(sub); ok {
				if n := pcreShortestLiteral(l); n > best {
					lits, best = l, n
				}
			}
		}
		return lits, best > 0
	case syntax.OpAlternate:
		for _, sub := range re.Sub {
			l, ok := pcreRE2RequiredLiterals(sub)
			if !ok {
				return nil, false
			}
			lits = append(lits, l...)
		}
		return lits, true
	}
	return nil, false
}

func pcreShortestLiteral(lits []pcreLiteral) int {
	n := -1
	for _, l := range lits {
		if n < 0 || len(l.s) < n {
			n = len(l.s)
		}
	}
	return n
}

// pcreIndexLiteral returns the first index of l in ASCII text, or -1 if absent.
func pcreIndexLiteral(text string, l pcreLiteral) int {
	if !l.fold {
		return strings.Index(text, l.s)
	}
	return pcreIndexFoldASCII(text, l.s)
}

// pcreHasLiteral reports whether ASCII text contains one of lits, or lits is
// empty.
func pcreHasLiteral(text string, lits []pcreLiteral) bool {
	if len(lits) == 0 {
		return true
	}
	for _, l := range lits {
		if pcreIndexLiteral(text, l) >= 0 {
			return true
		}
	}
	return false
}

// pcreContainsFoldASCII reports whether text contains lower, ignoring the
// case of ASCII letters in text.
func pcreContainsFoldASCII(text, lower string) bool {
	return pcreIndexFoldASCII(text, lower) >= 0
}

// pcreIndexFoldASCII returns the first index of lower in ASCII text, ignoring
// the case of ASCII letters in text, or -1 if absent. lower must be ASCII with
// no uppercase letters.
func pcreIndexFoldASCII(text, lower string) int {
	n := len(lower)
	if n == 0 {
		return 0
	}
	if n > len(text) {
		return -1
	}
	// If lower contains any case-invariant byte (such as '_' in "end_" or '.'
	// in "www." or ':' in "://"), scan with SIMD strings.IndexByte on that byte
	// and verify the surrounding bytes on candidate hits.
	anchor := -1
	for i := 0; i < n; i++ {
		if lower[i] < 'a' || lower[i] > 'z' {
			anchor = i
			break
		}
	}
	limit := len(text) - n
	if anchor >= 0 {
		ab := lower[anchor]
		if n == 1 {
			return strings.IndexByte(text, ab)
		}
		for off := 0; off <= limit; {
			i := strings.IndexByte(text[off+anchor:limit+anchor+1], ab)
			if i < 0 {
				return -1
			}
			pos := off + i
			if pcreEqualFoldASCII(text[pos:pos+n], lower) {
				return pos
			}
			off = pos + 1
		}
		return -1
	}
	// All bytes in lower are lowercase ASCII letters ('a'..'z'), so b|0x20 == c
	// matches exactly c and its uppercase counterpart.
	c0 := lower[0]
	for i := 0; i <= limit; i++ {
		if text[i]|0x20 != c0 {
			continue
		}
		j := 1
		for ; j < n; j++ {
			if text[i+j]|0x20 != lower[j] {
				break
			}
		}
		if j == n {
			return i
		}
	}
	return -1
}

func pcreEqualFoldASCII(text, lower string) bool {
	for i := 0; i < len(lower); i++ {
		c := lower[i]
		b := text[i]
		if b == c {
			continue
		}
		if c >= 'a' && c <= 'z' && b|0x20 == c {
			continue
		}
		return false
	}
	return true
}
