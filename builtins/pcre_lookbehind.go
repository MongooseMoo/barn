package builtins

import (
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"
)

// errPCREVariableLookbehind is the compile failure Toast's PCRE2 reports for a
// lookbehind branch that does not match a fixed number of characters.
var errPCREVariableLookbehind = errors.New("lookbehind assertion is not fixed length")

// errPCREQuantifierTooBig is PCRE2's compile failure for a {} quantifier
// count above pcreMaxQuantifier.
var errPCREQuantifierTooBig = errors.New("number too big in {} quantifier")

var errPCREGroupNesting = errors.New("parentheses are too deeply nested")
var errPCREBranchResetNames = errors.New("conflicting names in branch reset capture")
var errPCRENamedReference = errors.New("invalid named backreference")

// The default PCRE2 compile limit applies to all parenthesized groups.
const pcreMaxGroupDepth = 250

// pcreMaxQuantifier is PCRE2 10.42's MAX_REPEAT_COUNT. regexp2 accepts larger
// counts and expands them, so (\b{1737337}) took seconds per call (#876).
const pcreMaxQuantifier = 65535

// pcreMaxLookbehind is PCRE2 10.42's LOOKBEHIND_MAX: a longer fixed-length
// branch fails with "lookbehind is too complicated".
const pcreMaxLookbehind = 65535

// pcreMaxGroupNumber is PCRE2 10.42's MAX_GROUP_NUMBER: a longer \ digit run
// is not read as a back reference.
const pcreMaxGroupNumber = 65535

// errPCREOctalTooBig is PCRE2's compile failure for an octal escape above
// \377 in 8-bit non-UTF mode, which is how Toast compiles patterns.
var errPCREOctalTooBig = errors.New(`octal value is greater than \377 in 8-bit non-UTF-8 mode`)

// scanPCREPattern records capture numbering, translates quoted text for
// regexp2, and applies PCRE2 10.42's lookbehind rule, which Toast
// links (Debian libpcre2-8 10.42): every top-level branch of a lookbehind must
// match a fixed number of characters, though branches may differ from each
// other (pcre2_compile.c get_branchlength). regexp2 follows .NET and accepts
// any lookbehind, re-running an unbounded one backwards from every subject
// position, so Barn accepted patterns Toast rejects with E_INVARG and could
// spend seconds per call on them. Constructs this scanner does not recognize
// are left for regexp2 to judge. The same pass rejects a {} quantifier count
// above PCRE2's limit, which Toast also reports as a compile error.
func scanPCREPattern(pattern string, ungreedy bool) (string, []string, bool, error) {
	// The first pass records capture group widths, so a back reference
	// inside a lookbehind can use the width of a group defined after it.
	sizer := &pcreWidthScanner{p: pattern, names: map[string]int{}, ungreedy: ungreedy}
	sizer.scan()
	if sizer.err != nil {
		return "", nil, false, sizer.err
	}
	checker := &pcreWidthScanner{
		p: pattern, names: sizer.names, groupLens: sizer.groupLens, check: true, branchReset: sizer.branchReset, ungreedy: ungreedy,
	}
	checker.scan()
	if checker.err != nil {
		return "", nil, false, checker.err
	}
	if checker.translatedEnd != 0 {
		checker.translated.WriteString(pattern[checker.translatedEnd:])
		pattern = checker.translated.String()
	}
	return pattern, sizer.groups, sizer.branchReset, nil
}

// pcreWidthScanner computes the character width of pattern pieces: a
// non-negative count, or -1 when the piece can match strings of different
// lengths.
type pcreWidthScanner struct {
	p             string
	i             int
	extended      bool
	multiline     bool
	noAutoCapture bool
	ungreedy      bool
	check         bool
	branchReset   bool
	err           error
	ncap          int
	depth         int
	groupLens     map[int]int
	names         map[string]int
	groups        []string
	translated    strings.Builder
	translatedEnd int
}

func (s *pcreWidthScanner) scan() {
	if s.groupLens == nil {
		s.groupLens = map[int]int{}
	}
	for s.i < len(s.p) && s.err == nil {
		s.alternation(false)
		if s.i < len(s.p) && s.p[s.i] == ')' {
			s.i++ // unbalanced; regexp2 reports it
		}
	}
}

// alternation parses branches up to an unconsumed ')' or the end and returns
// each branch's width.
func (s *pcreWidthScanner) alternation(resetCaptures bool) []int {
	base := s.ncap
	widths := []int{s.sequence()}
	maxCapture := s.ncap
	for s.i < len(s.p) && s.p[s.i] == '|' && s.err == nil {
		s.i++
		if resetCaptures {
			s.ncap = base
		}
		widths = append(widths, s.sequence())
		maxCapture = max(maxCapture, s.ncap)
	}
	s.ncap = maxCapture
	return widths
}

// groupWidth is the width of a group whose branches must all agree.
func groupWidth(widths []int) int {
	for _, w := range widths[1:] {
		if w != widths[0] {
			return -1
		}
	}
	return widths[0]
}

func addWidth(total, w int) int {
	if total < 0 || w < 0 {
		return -1
	}
	return capWidth(total + w)
}

// capWidth keeps nested exact repeats from overflowing: any width past
// PCRE2's limit is rejected the same way.
func capWidth(w int) int {
	return min(w, pcreMaxLookbehind+1)
}

func (s *pcreWidthScanner) skipExtendedTrivia() {
	for s.extended && s.i < len(s.p) {
		c := s.p[s.i]
		if strings.IndexByte(" \t\n\r\f\v", c) >= 0 {
			s.i++
			continue
		}
		if c != '#' {
			return
		}
		if nl := strings.IndexByte(s.p[s.i:], '\n'); nl >= 0 {
			s.i += nl + 1
		} else {
			s.i = len(s.p)
		}
	}
}

func (s *pcreWidthScanner) sequence() int {
	total := 0
	for s.i < len(s.p) && s.err == nil {
		s.skipExtendedTrivia()
		if s.i == len(s.p) || s.p[s.i] == '|' || s.p[s.i] == ')' {
			break
		}
		prefix, w, atom := s.atom()
		s.i = min(s.i, len(s.p)) // an unterminated construct ends the pattern
		total = addWidth(total, prefix)
		if atom {
			w = s.quantify(w)
		}
		total = addWidth(total, w)
	}
	return total
}

// atom consumes one item. prefix is width that a following quantifier does
// not repeat (all but the last character of \Q...\E); atom reports whether a
// quantifier may follow.
func (s *pcreWidthScanner) atom() (prefix, width int, atom bool) {
	c := s.p[s.i]
	switch c {
	case '\\':
		return s.escape()
	case '[':
		s.i = skipPCREClass(s.p, s.i, s.translateQuote, func(pos int, escape byte) {
			s.translate(pos, pos+2, pcreWhitespace(escape, true))
		}) + 1
		return 0, 1, true
	case '(':
		return s.group()
	case '$':
		if !s.multiline {
			s.translate(s.i, s.i+1, pcreBeforeFinalNewline)
		}
		s.i++
		return 0, 0, true
	case '^':
		s.i++
		return 0, 0, true
	}
	_, size := utf8.DecodeRuneInString(s.p[s.i:])
	s.i += size
	return 0, 1, true
}

func (s *pcreWidthScanner) escape() (prefix, width int, atom bool) {
	s.i++ // backslash
	if s.i >= len(s.p) {
		return 0, 1, true
	}
	c := s.p[s.i]
	s.i++
	switch c {
	case 'Z':
		s.translate(s.i-2, s.i, pcreBeforeFinalNewline)
		return 0, 0, true
	case 'b', 'B', 'A', 'z', 'G', 'K':
		return 0, 0, true
	case 's', 'S':
		s.translate(s.i-2, s.i, pcreWhitespace(c, false))
		return 0, 1, true
	case 'X', 'R', 'C':
		return 0, -1, true
	case 'Q':
		start := s.i - 2
		quoted, next := pcreQuotedLiteral(s.p, s.i)
		s.translateQuote(start, next, quoted)
		s.i = next
		n := utf8.RuneCountInString(quoted)
		if n == 0 {
			return 0, 0, false
		}
		return n - 1, 1, true
	case 'E':
		return 0, 0, false
	case 'x', 'o', 'p', 'P', 'N':
		if s.i < len(s.p) && s.p[s.i] == '{' {
			if end := strings.IndexByte(s.p[s.i:], '}'); end >= 0 {
				s.i += end + 1
			}
		} else if c == 'x' {
			for n := 0; n < 2 && s.i < len(s.p) && isHexDigit(s.p[s.i]); n++ {
				s.i++
			}
		} else if c == 'p' || c == 'P' {
			s.i++
		}
		return 0, 1, true
	case 'c':
		s.i++
		return 0, 1, true
	case 'g':
		return 0, s.backrefG(), true
	case 'k':
		start := s.i - 2
		if s.i < len(s.p) {
			if close := closingDelim(s.p[s.i]); close != 0 {
				if end := strings.IndexByte(s.p[s.i+1:], close); end >= 0 {
					name := s.p[s.i+1 : s.i+1+end]
					s.i += end + 2
					if s.branchReset {
						s.translateNamedReference(start, name)
					}
					return 0, s.namedRef(name), true
				}
			}
		}
		return 0, 1, true
	}
	if c >= '1' && c <= '9' {
		// PCRE2 10.42 pcre2_compile.c PARSE_ESCAPE / read_number: a decimal
		// number above MAX_GROUP_NUMBER (65535) is not a group reference.
		// Then \8 and \9 are the literal digit, and any other digit starts
		// an octal escape of at most three digits. regexp2 would read the
		// whole digit run as a group number, so both are translated.
		start := s.i - 1
		n, isRef := int(c-'0'), true
		for s.i < len(s.p) && s.p[s.i] >= '0' && s.p[s.i] <= '9' {
			if isRef {
				n = n*10 + int(s.p[s.i]-'0')
				isRef = n <= pcreMaxGroupNumber
			}
			s.i++
		}
		if isRef && (n < 10 || c >= '8' || n <= len(s.groupLens)) {
			return 0, s.numberedRef(n), true
		}
		if c >= '8' {
			s.i = start + 1
			s.translate(start-1, s.i, string(c))
			return 0, 1, true
		}
		// An octal escape: at most three octal digits are one character.
		s.i = start
		v := 0
		for d := 0; d < 3 && s.i < len(s.p) && s.p[s.i] >= '0' && s.p[s.i] <= '7'; d++ {
			v = v*8 + int(s.p[s.i]-'0')
			s.i++
		}
		if v > 0xff {
			s.err = errPCREOctalTooBig
			return 0, 1, true
		}
		s.translate(start-1, s.i, `\x`+strconv.FormatInt(int64(v)|0x100, 16)[1:])
		return 0, 1, true
	}
	if c >= utf8.RuneSelf {
		s.i--
		_, size := utf8.DecodeRuneInString(s.p[s.i:])
		s.i += size
	}
	return 0, 1, true
}

// pcreQuotedLiteral reads the bytes after \Q up to \E or the pattern end.
func pcreQuotedLiteral(pattern string, start int) (string, int) {
	end := strings.Index(pattern[start:], `\E`)
	if end < 0 {
		return pattern[start:], len(pattern)
	}
	return pattern[start : start+end], start + end + 2
}

// translateQuote emits literal atoms that work both inside and outside a
// character class. In particular, a quoted digit cannot join a backreference.
func (s *pcreWidthScanner) translateQuote(start, end int, quoted string) {
	if !s.check {
		return
	}
	const hex = "0123456789abcdef"
	s.translated.WriteString(s.p[s.translatedEnd:start])
	for i := 0; i < len(quoted); i++ {
		b := quoted[i]
		if b < utf8.RuneSelf {
			s.translated.WriteString(`\x`)
			s.translated.WriteByte(hex[b>>4])
			b = hex[b&15]
		}
		s.translated.WriteByte(b)
	}
	s.translatedEnd = end
}

func (s *pcreWidthScanner) translate(start, end int, replacement string) {
	if !s.check {
		return
	}
	s.translated.WriteString(s.p[s.translatedEnd:start])
	s.translated.WriteString(replacement)
	s.translatedEnd = end
}

func isHexDigit(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func closingDelim(open byte) byte {
	switch open {
	case '<':
		return '>'
	case '\'':
		return '\''
	case '{':
		return '}'
	}
	return 0
}

// backrefG handles \gN, \g-N, \g{N}, \g{-N} and \g{name}; \g<...> and \g'...'
// are subroutine calls.
func (s *pcreWidthScanner) backrefG() int {
	if s.i >= len(s.p) {
		return 1
	}
	ref := ""
	switch s.p[s.i] {
	case '{':
		end := strings.IndexByte(s.p[s.i:], '}')
		if end < 0 {
			return 1
		}
		ref = s.p[s.i+1 : s.i+end]
		s.i += end + 1
	case '<', '\'':
		return -1
	default:
		start := s.i
		if s.p[s.i] == '-' || s.p[s.i] == '+' {
			s.i++
		}
		for s.i < len(s.p) && s.p[s.i] >= '0' && s.p[s.i] <= '9' {
			s.i++
		}
		ref = s.p[start:s.i]
	}
	if n, err := strconv.Atoi(ref); err == nil {
		if strings.HasPrefix(ref, "-") || strings.HasPrefix(ref, "+") {
			n += s.ncap
			if n <= s.ncap {
				n++ // \g-1 is the most recently opened group
			}
		}
		return s.numberedRef(n)
	}
	return s.namedRef(ref)
}

func (s *pcreWidthScanner) numberedRef(n int) int {
	if w, ok := s.groupLens[n]; ok {
		return w
	}
	return -1
}

func (s *pcreWidthScanner) namedRef(name string) int {
	if n, ok := s.names[name]; ok {
		return s.numberedRef(n)
	}
	return -1
}

// quantify applies a following quantifier to an item of width w.
func (s *pcreWidthScanner) quantify(w int) int {
	s.skipExtendedTrivia()
	if s.i >= len(s.p) {
		return w
	}
	var lo, hi int
	switch s.p[s.i] {
	case '*':
		lo, hi = 0, -1
		s.i++
	case '+':
		lo, hi = 1, -1
		s.i++
	case '?':
		lo, hi = 0, 1
		s.i++
	case '{':
		var ok bool
		lo, hi, ok = s.braceQuantifier()
		if !ok {
			return w // a literal '{', handled as the next atom
		}
	default:
		return w
	}
	end := s.i
	if s.ungreedy {
		s.skipExtendedTrivia()
	}
	if s.i < len(s.p) && (s.p[s.i] == '+' || s.p[s.i] == '?') {
		if s.ungreedy && s.p[s.i] == '?' {
			s.translate(s.i, s.i+1, "")
		}
		s.i++
	} else if s.ungreedy && lo != hi {
		s.translate(end, end, "?")
	}
	if w == 0 {
		return 0
	}
	if w < 0 || lo < 0 || lo != hi {
		return -1
	}
	return capWidth(w * min(lo, pcreMaxLookbehind+1))
}

// braceQuantifier parses {n}, {n,} or {n,m}. PCRE2 10.42 reads anything
// else, including {,m}, as literal text.
func (s *pcreWidthScanner) braceQuantifier() (lo, hi int, ok bool) {
	end := strings.IndexByte(s.p[s.i:], '}')
	if end < 0 {
		return 0, 0, false
	}
	body := s.p[s.i+1 : s.i+end]
	loText, hiText, comma := strings.Cut(body, ",")
	if !allDigits(loText) || (comma && hiText != "" && !allDigits(hiText)) {
		return 0, 0, false
	}
	if s.check && (pcreCountTooBig(loText) || pcreCountTooBig(hiText)) {
		s.err = errPCREQuantifierTooBig
	}
	lo, err := strconv.Atoi(loText)
	if err != nil {
		lo = -2 // too large to be one fixed count
	}
	hi = lo
	if comma {
		hi = -1
		if hiText != "" {
			if hi, err = strconv.Atoi(hiText); err != nil {
				hi = -1
			}
		}
	}
	s.i += end + 1
	return lo, hi, true
}

// pcreCountTooBig reports whether a run of decimal digits exceeds
// pcreMaxQuantifier, without overflowing on long runs or leading zeros.
func pcreCountTooBig(digits string) bool {
	n := 0
	for i := 0; i < len(digits); i++ {
		n = n*10 + int(digits[i]-'0')
		if n > pcreMaxQuantifier {
			return true
		}
	}
	return false
}

func allDigits(text string) bool {
	if text == "" {
		return false
	}
	for i := 0; i < len(text); i++ {
		if text[i] < '0' || text[i] > '9' {
			return false
		}
	}
	return true
}

func (s *pcreWidthScanner) group() (prefix, width int, atom bool) {
	if s.depth >= pcreMaxGroupDepth {
		s.err = errPCREGroupNesting
		return 0, -1, false
	}
	s.depth++
	defer func() { s.depth-- }()
	start := s.i
	rest := s.p[start+1:]
	switch {
	case strings.HasPrefix(rest, "?#"):
		if end := strings.IndexByte(rest, ')'); end >= 0 {
			s.i += end + 2
		} else {
			s.i = len(s.p)
		}
		return 0, 0, false
	case strings.HasPrefix(rest, "*"):
		if end := strings.IndexByte(rest, ')'); end >= 0 {
			s.i += end + 2
		} else {
			s.i = len(s.p)
		}
		return 0, 0, false
	case strings.HasPrefix(rest, "?=") || strings.HasPrefix(rest, "?!"):
		s.i += 3
		s.body()
		return 0, 0, true
	case strings.HasPrefix(rest, "?<=") || strings.HasPrefix(rest, "?<!"):
		s.i += 4
		for _, w := range s.body() {
			if s.check && s.err == nil && (w < 0 || w > pcreMaxLookbehind) {
				s.err = errPCREVariableLookbehind
			}
		}
		return 0, 0, true
	case strings.HasPrefix(rest, "?|"):
		s.branchReset = true
		s.i += 3
		s.translate(start, s.i, "(?:")
		return 0, groupWidth(s.groupBody(true)), true
	case strings.HasPrefix(rest, "?:") || strings.HasPrefix(rest, "?>"):
		s.i += 3
		return 0, groupWidth(s.body()), true
	case strings.HasPrefix(rest, "?P<"):
		return s.capture(4, '>')
	case strings.HasPrefix(rest, "?<"):
		return s.capture(3, '>')
	case strings.HasPrefix(rest, "?'"):
		return s.capture(3, '\'')
	case strings.HasPrefix(rest, "?P="):
		end := strings.IndexByte(rest, ')')
		if end < 0 {
			s.i = len(s.p)
			return 0, 1, true
		}
		name := rest[3:end]
		s.i += end + 2
		if s.check && (!pcreCaptureName(name) || s.names[name] == 0) {
			s.err = errPCRENamedReference
			return 0, -1, false
		}
		s.translateNamedReference(start, name)
		return 0, s.namedRef(name), true
	case strings.HasPrefix(rest, "?("):
		return s.conditional()
	case strings.HasPrefix(rest, "?"):
		return s.flagGroup()
	}
	s.i++
	if s.noAutoCapture {
		return 0, groupWidth(s.body()), true
	}
	n := s.noteCapture("")
	if s.branchReset {
		s.translateCapture(start, n)
	}
	w := groupWidth(s.body())
	s.noteCaptureWidth(n, w)
	return 0, w, true
}

// noteCapture records a group's opening order before descending into it.
func (s *pcreWidthScanner) noteCapture(name string) int {
	s.ncap++
	if !s.check {
		if s.ncap > len(s.groups) {
			s.groups = append(s.groups, name)
		} else if name != "" {
			if previous := s.groups[s.ncap-1]; previous != "" && previous != name {
				s.err = errPCREBranchResetNames
			}
			s.groups[s.ncap-1] = name
		}
	}
	return s.ncap
}

// body parses a group's alternation and its closing parenthesis.
func (s *pcreWidthScanner) body() []int {
	return s.groupBody(false)
}

func (s *pcreWidthScanner) groupBody(resetCaptures bool) []int {
	extended, multiline, noAutoCapture := s.extended, s.multiline, s.noAutoCapture
	widths := s.alternation(resetCaptures)
	s.extended, s.multiline, s.noAutoCapture = extended, multiline, noAutoCapture
	if s.i < len(s.p) && s.p[s.i] == ')' {
		s.i++
	}
	return widths
}

func (s *pcreWidthScanner) capture(skip int, close byte) (prefix, width int, atom bool) {
	start := s.i
	s.i += skip // past "(" and the group's prefix
	end := strings.IndexByte(s.p[s.i:], close)
	if end < 0 {
		s.i = len(s.p)
		return 0, 1, true
	}
	name := s.p[s.i : s.i+end]
	s.i += end + 1
	n := s.noteCapture(name)
	if _, ok := s.names[name]; !ok {
		s.names[name] = n
	}
	if s.branchReset && s.check {
		if !pcreCaptureName(name) || s.names[name] != n {
			s.err = errPCREBranchResetNames
			return 0, -1, false
		}
		s.translateCapture(start, n)
	}
	w := groupWidth(s.body())
	s.noteCaptureWidth(n, w)
	return 0, w, true
}

func pcreCaptureName(name string) bool {
	if name == "" || name[0] >= '0' && name[0] <= '9' {
		return false
	}
	for _, c := range name {
		switch {
		case c == '_', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		default:
			return false
		}
	}
	return true
}

func (s *pcreWidthScanner) translateCapture(start, n int) {
	if s.check {
		s.translate(start, s.i, "(?<"+strconv.Itoa(n)+">")
	}
}

func (s *pcreWidthScanner) translateNamedReference(start int, name string) {
	if !s.check {
		return
	}
	if s.branchReset && s.names[name] != 0 {
		name = strconv.Itoa(s.names[name])
	}
	s.translate(start, s.i, "\\k<"+name+">")
}

func (s *pcreWidthScanner) noteCaptureWidth(n, width int) {
	if s.check {
		return
	}
	if previous, ok := s.groupLens[n]; ok && previous != width {
		width = -1
	}
	s.groupLens[n] = width
}

// conditional handles (?(condition)yes|no). A missing no-branch matches the
// empty string, so a one-branch conditional is fixed only at width 0.
func (s *pcreWidthScanner) conditional() (prefix, width int, atom bool) {
	s.i += 2 // "(?"
	if strings.HasPrefix(s.p[s.i:], "(?") {
		s.group() // an assertion condition
	} else if end := strings.IndexByte(s.p[s.i:], ')'); end >= 0 {
		s.i += end + 1
	} else {
		s.i = len(s.p)
		return 0, 1, true
	}
	widths := s.body()
	if len(widths) == 1 {
		widths = append(widths, 0)
	}
	return 0, groupWidth(widths), true
}

// flagGroup handles (?flags) and (?flags:...). Subroutine calls such as (?R),
// (?1) and (?&name) have no fixed width here.
func (s *pcreWidthScanner) flagGroup() (prefix, width int, atom bool) {
	j := s.i + 2
	for j < len(s.p) && (s.p[j] >= 'a' && s.p[j] <= 'z' || s.p[j] >= 'A' && s.p[j] <= 'Z' || s.p[j] == '-' || s.p[j] == '^') {
		j++
	}
	if j >= len(s.p) || (s.p[j] != ')' && s.p[j] != ':') {
		if end := strings.IndexByte(s.p[s.i:], ')'); end >= 0 {
			s.i += end + 1
		} else {
			s.i = len(s.p)
		}
		return 0, -1, true
	}
	extended, multiline, noAutoCapture := s.extended, s.multiline, s.noAutoCapture
	flags := s.p[s.i+2 : j]
	if strings.HasPrefix(flags, "^") {
		extended, multiline, noAutoCapture = false, false, false
	}
	on := true
	for k := 0; k < len(flags); k++ {
		switch flags[k] {
		case '-':
			on = false
		case 'x':
			extended = on
		case 'm':
			multiline = on
		case 'n':
			noAutoCapture = on
		}
	}
	s.i = j + 1
	if s.p[j] == ')' {
		s.extended, s.multiline, s.noAutoCapture = extended, multiline, noAutoCapture
		return 0, 0, false
	}
	oldExtended, oldMultiline, oldNoAutoCapture := s.extended, s.multiline, s.noAutoCapture
	s.extended, s.multiline, s.noAutoCapture = extended, multiline, noAutoCapture
	w := groupWidth(s.body())
	s.extended, s.multiline, s.noAutoCapture = oldExtended, oldMultiline, oldNoAutoCapture
	return 0, w, true
}
