package builtins

import (
	"regexp"
	"regexp/syntax"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/MongooseMoo/barn/types"
	"github.com/dlclark/regexp2"
)

// MOO code calls match()/rmatch() with a small recurring set of patterns
// ($string_utils:regexp_quote alone runs rmatch(s, "[][$^.*+?%].*") on every
// call), so re-translating and re-compiling per call dominated allocation on
// the Mongoose workload (~3.9GB per 28s profile in regexp/syntax).
//
// The cache is bounded: MOO code can synthesize unlimited distinct patterns, so
// the map is dropped wholesale once it exceeds regexpCacheCap rather than grown.
// Wholesale eviction keeps the hit path a single RLock + map read; entries in
// flight stay valid because *regexp.Regexp is immutable and callers hold their
// own reference.
const regexpCacheCap = 1024

// regexpCacheKey must capture every input to the compiled pattern. Case and
// anchoring are folded into the Go pattern by the callers, not into the MOO
// pattern, so both flags are part of the key.
type regexpCacheKey struct {
	pattern       string
	caseSensitive bool
	anchored      bool
	rightmost     bool
	rawPCRE       bool
}

// pcreMatchTimeout bounds a single pcre_match/pcre_replace evaluation. PCRE2
// stops a runaway pattern through its match limit and Toast raises E_INVARG;
// regexp2 is a backtracking engine with the same failure mode, so the timeout
// is the equivalent guard and surfaces as the same E_INVARG.
const pcreMatchTimeout = 2 * time.Second

// pcrePattern is a compiled pcre_match()/pcre_replace() pattern. Toast runs
// these on PCRE2, so lookaround, backreferences and (?P<name>) groups must
// work; Go's RE2 regexp rejects all three, hence regexp2. groups lists the
// capture groups in PCRE numbering (left to right by opening parenthesis):
// the group's name, or "" for an unnamed group. regexp2 follows .NET and
// numbers unnamed groups before named ones, so the MOO-visible keys come from
// this list rather than from regexp2's numbering.
//
// re2 and prefilter are Go regexp forms of the pattern used by pcre_match on
// ASCII subjects (pcre_re2.go); groupKeys are the result map's keys, "0" and
// then one per entry of groups.
type pcrePattern struct {
	re        *regexp2.Regexp
	groups    []string
	groupKeys []types.Value

	re2             *regexp.Regexp
	re2Contextual   bool
	re2Dollar       bool
	re2Prefix       pcreLiteral
	re2Literals     []pcreLiteral
	prefilter       *regexp.Regexp
	prefilterDollar bool
	// prefilterLiterals holds strings one of which every prefilter match
	// contains; empty when none was found.
	prefilterLiterals []pcreLiteral
}

// pcreGroupKeys returns pcre_match's map keys for groups: "0" for the whole
// match, then each group's name, or its PCRE number when it has none.
func pcreGroupKeys(groups []string) []types.Value {
	keys := make([]types.Value, 0, len(groups)+1)
	keys = append(keys, types.NewStr("0"))
	for i, name := range groups {
		if name == "" {
			name = strconv.Itoa(i + 1)
		}
		keys = append(keys, types.NewStr(name))
	}
	return keys
}

// MatchString reports whether the pattern matches anywhere in s.
func (p *pcrePattern) MatchString(s string) bool {
	ok, err := p.re.MatchString(s)
	return err == nil && ok
}

// cachedPCREPattern returns the compiled pattern for the raw PCRE patterns
// accepted by pcre_match() and pcre_replace(). Raw PCRE patterns use a distinct
// key space from translated MOO patterns, even when the source text and flags
// match.
func cachedPCREPattern(pattern string, caseSensitive bool) (*pcrePattern, error) {
	key := regexpCacheKey{pattern: pattern, caseSensitive: caseSensitive, rawPCRE: true}

	regexpCacheMu.RLock()
	entry, ok := regexpCache[key]
	regexpCacheMu.RUnlock()
	if ok {
		return entry.pcre, entry.err
	}

	// RE2 compatibility mode keeps regexp2's lookaround and backreferences and
	// adds PCRE's (?P<name>) syntax and ASCII \w \d \s classes (PCRE2 without
	// UCP), which is what Toast compiles.
	opts := regexp2.RegexOptions(regexp2.RE2)
	if !caseSensitive {
		opts |= regexp2.IgnoreCase
	}
	err := checkPCRELookbehinds(pattern)
	var re *regexp2.Regexp
	if err == nil {
		re, err = regexp2.Compile(pattern, opts)
	}
	if err == nil {
		re.MatchTimeout = pcreMatchTimeout
		groups := pcreCaptureGroups(pattern)
		p := &pcrePattern{re: re, groups: groups, groupKeys: pcreGroupKeys(groups)}
		compilePCRERE2(p, pattern, caseSensitive)
		entry = regexpCacheEntry{pcre: p}
	} else {
		entry = regexpCacheEntry{err: err}
	}

	regexpCacheMu.Lock()
	if len(regexpCache) >= regexpCacheCap {
		regexpCache = make(map[regexpCacheKey]regexpCacheEntry, regexpCacheCap)
	}
	regexpCache[key] = entry
	regexpCacheMu.Unlock()

	return entry.pcre, entry.err
}

// pcreCaptureGroups scans a PCRE pattern and returns its capture groups in
// PCRE numbering order: the name of each named group ((?P<n>), (?<n>), (?'n'))
// or "" for a plain (...) group. Non-capturing constructs — (?:, lookaround,
// atomic groups, inline flags, comments — are skipped, as are escapes and the
// contents of character classes.
func pcreCaptureGroups(pattern string) []string {
	var groups []string
	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '\\':
			i++ // the escaped character is never syntax
		case '[':
			i = skipPCREClass(pattern, i)
		case '(':
			if i+1 >= len(pattern) || pattern[i+1] != '?' {
				if i+1 < len(pattern) && pattern[i+1] == '*' {
					continue // (*VERB) control verb, not a group
				}
				groups = append(groups, "")
				continue
			}
			rest := pattern[i+2:]
			if strings.HasPrefix(rest, "#") {
				// A (?#...) comment ends at the first ')'; parentheses
				// inside it are comment text, not groups.
				end := strings.IndexByte(rest, ')')
				if end < 0 {
					return groups
				}
				i += 2 + end
				continue
			}
			var close byte
			switch {
			case strings.HasPrefix(rest, "P<"):
				rest, close = rest[1:], '>'
			case strings.HasPrefix(rest, "<") && !strings.HasPrefix(rest, "<=") && !strings.HasPrefix(rest, "<!"):
				close = '>'
			case strings.HasPrefix(rest, "'"):
				close = '\''
			default:
				continue // non-capturing construct
			}
			end := strings.IndexByte(rest[1:], close)
			if end < 0 {
				continue
			}
			groups = append(groups, rest[1:1+end])
		}
	}
	return groups
}

// skipPCREClass returns the index of the ']' closing the character class that
// opens at pattern[start], honoring a leading ']' or '^]' literal and escapes.
func skipPCREClass(pattern string, start int) int {
	i := start + 1
	if i < len(pattern) && pattern[i] == '^' {
		i++
	}
	if i < len(pattern) && pattern[i] == ']' {
		i++
	}
	for ; i < len(pattern); i++ {
		switch pattern[i] {
		case '\\':
			i++
		case '[':
			// POSIX class such as [:alpha:] inside the set.
			if i+1 < len(pattern) && pattern[i+1] == ':' {
				if end := strings.Index(pattern[i+2:], ":]"); end >= 0 {
					i += 2 + end + 1
				}
			}
		case ']':
			return i
		}
	}
	return len(pattern)
}

// regexpCacheEntry also memoizes failures: an invalid pattern costs the same
// translate+compile work as a valid one and is equally repeatable from MOO.
type regexpCacheEntry struct {
	moo                *mooRegexp
	pcre               *pcrePattern
	requiresSuffixScan bool
	err                error
}

// mooRegexp uses RE2 for ordinary patterns. For directional assertions and
// backreferences it uses the time-bounded engine of the PCRE builtins.
type mooRegexp struct {
	*regexp.Regexp
	extended  *regexp2.Regexp
	rightmost bool
	// firstBytes, on an anchored RE2 pattern, marks every byte a match can
	// begin with. It is nil when the pattern can match the empty string.
	firstBytes *[256]bool
	// maxLen, on an anchored RE2 pattern, is the most characters a match can
	// span, or -1 when that is unbounded; progLen is its program length.
	// rmatch's bounded backward scan prices its match attempts with them.
	maxLen, progLen int
	// anchored, on a greedy-prefix rightmost pattern, is the same MOO pattern
	// anchored at the start of its input, for rmatch's backward scan.
	anchored *mooRegexp
}

func (re *mooRegexp) find(subject string) ([]int, error) {
	if re.extended == nil {
		return re.FindStringSubmatchIndex(subject), nil
	}
	match, err := re.extended.FindStringMatch(subject)
	if err != nil || match == nil {
		// regexp2 reports a match timeout here. The MOO builtins return
		// E_QUOTA for an aborted search, as Toast's do_match does.
		return nil, err
	}

	cv := types.CharViewOf(subject)
	groups := match.Groups()
	if re.rightmost {
		// The named wrapper follows the original unnamed captures.
		groups[0] = groups[len(groups)-1]
		groups = groups[:len(groups)-1]
	}
	groups = groups[:min(len(groups), 10)]
	loc := make([]int, 0, 2*len(groups))
	for _, group := range groups {
		if len(group.Captures) == 0 {
			loc = append(loc, -1, -1)
		} else {
			loc = append(loc, cv.ByteOffset(group.Index), cv.ByteOffset(group.Index+group.Length))
		}
	}
	return loc, nil
}

var (
	regexpCacheMu sync.RWMutex
	regexpCache   = make(map[regexpCacheKey]regexpCacheEntry)
)

// cachedMOOPattern returns the compiled MOO pattern. anchored constrains
// the starting position to byte zero for rmatch's legacy suffix scan.
func cachedMOOPattern(pattern string, caseSensitive, anchored bool) (*mooRegexp, error) {
	key := regexpCacheKey{pattern: pattern, caseSensitive: caseSensitive, anchored: anchored}

	regexpCacheMu.RLock()
	entry, ok := regexpCache[key]
	regexpCacheMu.RUnlock()
	if ok {
		return entry.moo, entry.err
	}

	entry = compileMOOPattern(pattern, caseSensitive, anchored)

	regexpCacheMu.Lock()
	if len(regexpCache) >= regexpCacheCap {
		regexpCache = make(map[regexpCacheKey]regexpCacheEntry, regexpCacheCap)
	}
	regexpCache[key] = entry
	regexpCacheMu.Unlock()

	return entry.moo, entry.err
}

// cachedMOORightmostPattern compiles a regexp that selects the match with the
// greatest starting byte in one pass. The leading greedy wildcard fixes the
// overall match at byte zero while forcing the captured MOO pattern as far
// right as it can go; the caller removes that wrapper capture from the result.
//
// Assertions about the beginning of the input or a word boundary observe the
// artificial start of every suffix in the historical rmatch implementation.
// Those patterns must keep the suffix scan to preserve exact behavior.
func cachedMOORightmostPattern(pattern string, caseSensitive bool) (*mooRegexp, bool, error) {
	key := regexpCacheKey{pattern: pattern, caseSensitive: caseSensitive, rightmost: true}

	regexpCacheMu.RLock()
	entry, ok := regexpCache[key]
	regexpCacheMu.RUnlock()
	if ok {
		return entry.moo, entry.requiresSuffixScan, entry.err
	}

	entry = compileMOORightmostPattern(pattern, caseSensitive)

	regexpCacheMu.Lock()
	if len(regexpCache) >= regexpCacheCap {
		regexpCache = make(map[regexpCacheKey]regexpCacheEntry, regexpCacheCap)
	}
	regexpCache[key] = entry
	regexpCacheMu.Unlock()

	return entry.moo, entry.requiresSuffixScan, entry.err
}

func compileMOOPattern(pattern string, caseSensitive, anchored bool) regexpCacheEntry {
	pat, extended, err := translateMOOPattern(pattern)
	if err != nil {
		return regexpCacheEntry{err: err}
	}
	pat = "(?m)" + pat
	if !caseSensitive {
		pat = "(?i)" + pat
	}
	if anchored {
		pat = "\\A(?:" + pat + ")"
	}
	entry := compileMOORegexp(pat, extended, false)
	if anchored && !extended && entry.err == nil {
		setAnchoredScanFacts(entry.moo, pat)
	}
	return entry
}

func compileMOORightmostPattern(pattern string, caseSensitive bool) regexpCacheEntry {
	pat, extended, err := translateMOOPattern(pattern)
	if err != nil {
		return regexpCacheEntry{err: err}
	}
	pat = "(?m)" + pat
	if !caseSensitive {
		pat = "(?i)" + pat
	}

	if extended {
		return compileMOORegexp("\\A(?s:.*)(?<rightmost>"+pat+")", true, true)
	}
	parsed, err := syntax.Parse(pat, syntax.Perl)
	if err != nil {
		return regexpCacheEntry{err: err}
	}
	if regexpNeedsSuffixContext(parsed) {
		entry := compileMOOPattern(pattern, caseSensitive, true)
		entry.requiresSuffixScan = true
		return entry
	}

	entry := compileMOORegexp("\\A(?s:.*)("+pat+")", false, false)
	if entry.err != nil {
		return entry
	}
	anchored := compileMOOPattern(pattern, caseSensitive, true)
	if anchored.err != nil {
		return anchored
	}
	entry.moo.anchored = anchored.moo
	return entry
}

// setAnchoredScanFacts records on re, compiled from the anchored RE2 pattern
// pat, the facts rmatch's backward scan uses: firstBytes, maxLen and progLen.
func setAnchoredScanFacts(re *mooRegexp, pat string) {
	re.maxLen = -1
	parsed, err := syntax.Parse(pat, syntax.Perl)
	if err != nil {
		return
	}
	simple := parsed.Simplify()
	prog, err := syntax.Compile(simple)
	if err != nil {
		return
	}
	re.firstBytes = regexpFirstBytes(prog)
	re.maxLen = regexpMaxLen(simple)
	re.progLen = len(prog.Inst)
}

// regexpMaxLen returns the most characters a match of re can span, or -1
// when that is unbounded.
func regexpMaxLen(re *syntax.Regexp) int {
	switch re.Op {
	case syntax.OpLiteral:
		return len(re.Rune)
	case syntax.OpCharClass, syntax.OpAnyCharNotNL, syntax.OpAnyChar:
		return 1
	case syntax.OpCapture, syntax.OpQuest:
		return regexpMaxLen(re.Sub[0])
	case syntax.OpRepeat:
		sub := regexpMaxLen(re.Sub[0])
		if re.Max < 0 || sub < 0 {
			return -1
		}
		return re.Max * sub
	case syntax.OpConcat, syntax.OpAlternate:
		total := 0
		for _, sub := range re.Sub {
			n := regexpMaxLen(sub)
			if n < 0 {
				return -1
			}
			if re.Op == syntax.OpConcat {
				total += n
			} else {
				total = max(total, n)
			}
		}
		return total
	case syntax.OpStar, syntax.OpPlus:
		return -1
	default: // Empty-width operators and OpNoMatch consume nothing.
		return 0
	}
}

// regexpFirstBytes returns the bytes that can begin a match of the compiled
// RE2 program prog, or nil when it can match the empty string. Zero-width
// assertions are treated as always passing, and any rune at or above U+0080
// admits every byte from 0x80 up (an invalid byte decodes as U+FFFD), so the
// set may admit bytes that cannot begin a match but never excludes one that
// can.
func regexpFirstBytes(prog *syntax.Prog) *[256]bool {
	var first [256]bool
	markASCII := func(lo, hi rune) {
		for r := lo; r <= hi && r < utf8.RuneSelf; r++ {
			first[r] = true
		}
		if hi >= utf8.RuneSelf {
			for b := utf8.RuneSelf; b < len(first); b++ {
				first[b] = true
			}
		}
	}
	markRune := func(r rune, fold bool) {
		markASCII(r, r)
		if !fold {
			return
		}
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			markASCII(f, f)
		}
	}
	visited := make([]bool, len(prog.Inst))
	stack := []uint32{uint32(prog.Start)}
	for len(stack) > 0 {
		pc := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if visited[pc] {
			continue
		}
		visited[pc] = true
		inst := &prog.Inst[pc]
		fold := syntax.Flags(inst.Arg)&syntax.FoldCase != 0
		switch inst.Op {
		case syntax.InstAlt, syntax.InstAltMatch:
			stack = append(stack, inst.Out, inst.Arg)
		case syntax.InstCapture, syntax.InstNop, syntax.InstEmptyWidth:
			stack = append(stack, inst.Out)
		case syntax.InstFail:
		case syntax.InstRune1:
			markRune(inst.Rune[0], fold)
		case syntax.InstRune:
			if len(inst.Rune) == 1 {
				markRune(inst.Rune[0], fold)
				break
			}
			for i := 0; i+1 < len(inst.Rune); i += 2 {
				markASCII(inst.Rune[i], inst.Rune[i+1])
			}
		case syntax.InstRuneAny:
			markASCII(0, unicode.MaxRune)
		case syntax.InstRuneAnyNotNL:
			markASCII(0, '\n'-1)
			markASCII('\n'+1, unicode.MaxRune)
		default: // InstMatch: the pattern can match the empty string.
			return nil
		}
	}
	return &first
}

func compileMOORegexp(pat string, extended, rightmost bool) regexpCacheEntry {
	if extended {
		re, err := regexp2.Compile(pat, regexp2.RE2)
		if err != nil {
			return regexpCacheEntry{err: err}
		}
		re.MatchTimeout = pcreMatchTimeout
		return regexpCacheEntry{moo: &mooRegexp{extended: re, rightmost: rightmost}}
	}
	re, err := regexp.Compile(pat)
	if err != nil {
		return regexpCacheEntry{err: err}
	}
	return regexpCacheEntry{moo: &mooRegexp{Regexp: re}}
}

func regexpNeedsSuffixContext(re *syntax.Regexp) bool {
	switch re.Op {
	case syntax.OpBeginLine, syntax.OpBeginText, syntax.OpWordBoundary, syntax.OpNoWordBoundary:
		return true
	}
	for _, sub := range re.Sub {
		if regexpNeedsSuffixContext(sub) {
			return true
		}
	}
	return false
}

func resetRegexpCacheForTest() {
	regexpCacheMu.Lock()
	regexpCache = make(map[regexpCacheKey]regexpCacheEntry)
	regexpCacheMu.Unlock()
}

func regexpCacheLenForTest() int {
	regexpCacheMu.RLock()
	defer regexpCacheMu.RUnlock()
	return len(regexpCache)
}
