package builtins

import (
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-regexp/pcre2"
)

// PCRE2 applies its match limit to each start position, so one search that
// backtracks heavily at many starts can run for seconds, with no chance to
// check a deadline. pcreSearch.find therefore searches under pcreQuickLimit
// first, which ordinary searches never reach. A search that does reach it is
// repeated one start at a time under the full limit: the deadline is checked
// between starts, and Go's linear-time regexp skips starts that cannot match.
const pcreQuickLimit = 1000

var pcreQuickContext = func() *pcre2.MatchContext {
	ctx := pcreMatchContext.Copy()
	ctx.SetMatchLimit(pcreQuickLimit)
	return ctx
}()

// One start can backtrack for many seconds before it reaches the full match
// limit, so pcreMatchBy raises the limit in steps and checks the deadline
// between them. A limit only stops a search: a search that ends under a lower
// limit gives the same result under the full one, so only the time changes.
var pcreSteppedContexts = func() []*pcre2.MatchContext {
	var steps []*pcre2.MatchContext
	for limit := uint32(4 * pcreQuickLimit); limit < pcreFullLimit; limit *= 4 {
		ctx := pcreMatchContext.Copy()
		ctx.SetMatchLimit(limit)
		steps = append(steps, ctx)
	}
	return append(steps, pcreMatchContext)
}()

// pcreMatchBy is pcre2.Match under the full limits, stopped between limit
// steps once deadline passes. It returns PCRE2_ERROR_NOMATCH when stopped;
// callers check the deadline after every search. A zero deadline searches
// under the full limits at once.
func pcreMatchBy(deadline time.Time, code *pcre2.Code, subject []byte, start int, options uint32, data *pcre2.MatchData) int {
	if deadline.IsZero() {
		return pcre2.Match(code, subject, uint64(start), options, data, pcreMatchContext)
	}
	for _, ctx := range pcreSteppedContexts {
		rc := pcre2.Match(code, subject, uint64(start), options, data, ctx)
		if rc != pcre2.PCRE2_ERROR_MATCHLIMIT || ctx == pcreMatchContext {
			return rc
		}
		if time.Until(deadline) <= 0 {
			return pcre2.PCRE2_ERROR_NOMATCH
		}
	}
	panic("unreachable")
}

// pcreStarts finds where a pattern could match. Each start it skips is one
// where PCRE2 cannot match; a start it returns may still fail, because
// lookaround is dropped from the Go form. Captures always come from PCRE2.
type pcreStarts struct {
	re *regexp.Regexp
	// after is re behind one character, for searches past the subject start:
	// it gives ^, \b and \B their left context. It is nil without them.
	after *regexp.Regexp
	// dollar means a subject with a newline cannot use this form, because
	// Go's $ does not match before a final newline.
	dollar bool
	// foldedWord means a subject with U+017F or U+212A cannot use this form:
	// Go's caseless \w matches them, as they fold to s and k, and PCRE2's
	// does not.
	foldedWord bool
}

// usable reports whether the Go form agrees with PCRE2 on text.
func (p *pcreStarts) usable(text string) bool {
	if p.dollar && strings.IndexByte(text, '\n') >= 0 {
		return false
	}
	return !p.foldedWord || !strings.ContainsAny(text, "\u017f\u212a")
}

// newPcreStarts returns nil when the pattern has no Go form.
func newPcreStarts(pattern string, options uint32) *pcreStarts {
	const known = pcre2.PCRE2_CASELESS | pcre2.PCRE2_MULTILINE | pcre2.PCRE2_DOTALL |
		pcre2.PCRE2_UNGREEDY | pcre2.PCRE2_UTF
	if options&^uint32(known) != 0 {
		return nil
	}
	form, ok := pcreRE2Translate(pattern, true)
	if !ok {
		return nil
	}
	// Greediness changes which match a start gives, not whether it matches.
	flags := ""
	if options&pcre2.PCRE2_CASELESS != 0 {
		flags += "i"
	}
	if options&pcre2.PCRE2_MULTILINE != 0 {
		flags += "m"
	}
	if options&pcre2.PCRE2_DOTALL != 0 {
		flags += "s"
	}
	if flags != "" {
		flags = "(?" + flags + ")"
	}
	re, err := regexp.Compile(flags + form.pattern)
	if err != nil {
		return nil
	}
	starts := &pcreStarts{
		re:     re,
		dollar: form.dollar && options&pcre2.PCRE2_MULTILINE == 0,
		foldedWord: options&pcre2.PCRE2_CASELESS != 0 && options&pcre2.PCRE2_UTF != 0 &&
			(strings.Contains(pattern, `\w`) || strings.Contains(pattern, `\W`)),
	}
	if form.contextual {
		if starts.after, err = regexp.Compile("(?s:.)" + flags + "(?:" + form.pattern + ")"); err != nil {
			return nil
		}
	}
	return starts
}

// next returns the first possible start at or after from, or -1.
func (p *pcreStarts) next(subject []byte, from int) int {
	if p.after == nil || from == 0 {
		if loc := p.re.FindIndex(subject[from:]); loc != nil {
			return from + loc[0]
		}
		return -1
	}
	_, width := utf8.DecodeLastRune(subject[:from])
	from -= width
	loc := p.after.FindIndex(subject[from:])
	if loc == nil {
		return -1
	}
	from += loc[0]
	_, width = utf8.DecodeRune(subject[from:])
	return from + width
}

// pcreGoSubject returns subject for Go's regexp. Without PCRE2_UTF every byte
// is one character, so each high byte becomes a byte that is invalid UTF-8
// wherever it stands, which Go also reads as one character. The patterns
// pcreRE2Translate accepts cannot tell high bytes apart.
func pcreGoSubject(subject []byte, utf bool) []byte {
	if utf {
		return subject
	}
	var out []byte
	for i, c := range subject {
		if c >= utf8.RuneSelf {
			if out == nil {
				out = append(out, subject...)
			}
			out[i] = 0xff
		}
	}
	if out == nil {
		return subject
	}
	return out
}

// pcreStartsIndependent reports whether trying each start separately gives
// the same match as one search. Verbs such as (*COMMIT) end or move the whole
// search, and \G compares with where the search began.
func pcreStartsIndependent(pattern string) bool {
	return !strings.Contains(pattern, "(*") && !strings.Contains(pattern, `\G`)
}

// findByStart repeats a search that reached pcreQuickLimit. It returns
// PCRE2_ERROR_NOMATCH once the deadline passes; callers check the deadline
// after every search.
func (s *pcreSearch) findByStart(re *pcrePattern, start int) int {
	utf := re.options&pcre2.PCRE2_UTF != 0
	starts := re.starts()
	if starts != nil && !starts.usable(s.text) {
		starts = nil
	}
	if starts != nil && s.goSubject == nil {
		s.goSubject = pcreGoSubject(s.subject, utf)
	}
	for start <= len(s.subject) {
		if !s.deadline.IsZero() && time.Until(s.deadline) <= 0 {
			break
		}
		if starts != nil {
			if start = starts.next(s.goSubject, start); start < 0 {
				break
			}
		}
		// The first search checked the subject's UTF-8.
		rc := pcreMatchBy(s.deadline, re.code, s.subject, start, pcre2.PCRE2_ANCHORED|pcre2.PCRE2_NO_UTF_CHECK, s.data)
		if rc != pcre2.PCRE2_ERROR_NOMATCH {
			return rc
		}
		width := 1
		if utf && start < len(s.subject) {
			_, width = utf8.DecodeRune(s.subject[start:])
		}
		start += width
	}
	return pcre2.PCRE2_ERROR_NOMATCH
}
