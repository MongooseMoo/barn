package builtins

import (
	"hash/maphash"
	"regexp"
	"regexp/syntax"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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
// Wholesale eviction keeps the hit path a single bucket lookup. Entries in
// flight stay valid because *regexp.Regexp is immutable and callers hold their
// own reference.
const regexpCacheCap = 1024

// regexpCacheByteCap bounds the pattern source the cache holds. A compiled
// entry's size grows with its pattern (about 28 bytes per pattern byte for an
// rmatch() entry), so the entry cap alone let one-shot long patterns, such as
// random_bytes() used as a pattern, retain megabytes of compiled programs. The
// budget fits the full entry cap at a 32-byte average pattern; a pattern larger
// than the budget is compiled per call and never retained.
const regexpCacheByteCap = 32 * 1024

// regexpCacheKey must capture every input to the compiled pattern. Case and
// anchoring are folded into the Go pattern by the callers, not into the MOO
// pattern, so both flags are part of the key.
type regexpCacheKey struct {
	pattern       string
	caseSensitive bool
	anchored      bool
	rightmost     bool
	rawPCRE       bool
	ungreedy      bool
}

// pcreMatchTimeout is the elapsed budget checked around pattern preparation
// and between match calls. Compilation and matching can only be checked after
// they return. The shared regexp2 pattern also has an approximate timeout per
// call, fixed when compiled. Barn returns E_INVARG on timeout.
const pcreMatchTimeout = 2 * time.Second

const pcreBeforeFinalNewline = "(?=\\n?\\z)"

// pcreWhitespace spells the default PCRE ASCII whitespace classes. The
// complement must also work as a member of a larger bracket class.
func pcreWhitespace(escape byte, inClass bool) string {
	set := "\\x09-\\x0d\\x20"
	if escape == 'S' {
		set = "\\x00-\\x08\\x0e-\\x1f\\x21-\U0010ffff"
	}
	if inClass {
		return set
	}
	return "[" + set + "]"
}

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
	re               *regexp2.Regexp
	groups           []string
	groupKeys        []types.Value
	sequentialGroups bool

	re2             *regexp.Regexp
	re2Contextual   bool
	re2Dollar       bool
	re2Nullable     bool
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
	return cachedPCREPatternWithMode(pattern, caseSensitive, false)
}

func cachedPCREPatternWithMode(pattern string, caseSensitive, ungreedy bool) (*pcrePattern, error) {
	key := regexpCacheKey{pattern: pattern, caseSensitive: caseSensitive, rawPCRE: true, ungreedy: ungreedy}

	entry, ok := loadRegexpCacheEntry(key)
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
	compiledPattern, groups, sequentialGroups, err := scanPCREPattern(pattern, ungreedy)
	var re *regexp2.Regexp
	if err == nil {
		re, err = regexp2.Compile(compiledPattern, opts)
	}
	if err == nil {
		re.MatchTimeout = pcreMatchTimeout
		p := &pcrePattern{re: re, groups: groups, groupKeys: pcreGroupKeys(groups), sequentialGroups: sequentialGroups}
		if !ungreedy {
			compilePCRERE2(p, pattern, caseSensitive)
		}
		entry = regexpCacheEntry{pcre: p}
	} else {
		entry = regexpCacheEntry{err: err}
	}

	storeRegexpCacheEntry(key, entry)

	return entry.pcre, entry.err
}

// skipPCREClass returns the index of the ']' closing the character class that
// opens at pattern[start], honoring a leading ']' or '^]' literal and escapes.
func skipPCREClass(pattern string, start int, onQuote func(start, end int, quoted string), onWhitespace func(int, byte)) int {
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
			if i+1 < len(pattern) && pattern[i+1] == 'Q' {
				quoted, end := pcreQuotedLiteral(pattern, i+2)
				if onQuote != nil {
					onQuote(i, end, quoted)
				}
				i = end - 1
			} else {
				if onWhitespace != nil && i+1 < len(pattern) && (pattern[i+1] == 's' || pattern[i+1] == 'S') {
					onWhitespace(i, pattern[i+1])
				}
				i++
			}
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
	moo  *mooRegexp
	pcre *pcrePattern
	err  error
}

// mooRegexp uses RE2 for ordinary patterns. For directional assertions and
// backreferences it uses the time-bounded engine of the PCRE builtins.
type mooRegexp struct {
	*regexp.Regexp
	extended  *regexp2.Regexp
	rightmost bool
	// firstBytes marks possible starts for match and rmatch. It is nil for
	// patterns that can match empty or use Go's own literal prefix search.
	firstBytes *[256]bool
	// follow holds up to two mandatory rune tests after the first byte.
	follow []syntax.Inst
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
		start := 0
		if re.firstBytes != nil {
			start = re.firstCandidate(subject)
			if start == len(subject) {
				return nil, nil
			}
			// Keep the preceding rune for line, text and word assertions.
			// It cannot itself start a match, even at a new input boundary.
			if start > 0 {
				_, size := utf8.DecodeLastRuneInString(subject[:start])
				start -= size
			}
		}
		return re.findFrom(subject, start), nil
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

// firstCandidate skips impossible starts. A first digit alone, for example,
// admits every "42" in a search for three consecutive digits. Check a bounded
// prefix so even many near misses take linear time. At a non-ASCII byte leave
// rune decoding (including invalid UTF-8) to the full matcher.
func (re *mooRegexp) firstCandidate(subject string) int {
	first := re.firstBytes
next:
	for i := 0; i < len(subject); i++ {
		if !first[subject[i]] {
			continue
		}
		if subject[i] >= utf8.RuneSelf {
			return i
		}
		for j := range re.follow {
			k := i + 1 + j
			if k >= len(subject) {
				return len(subject)
			}
			if subject[k] >= utf8.RuneSelf {
				return i
			}
			if !re.follow[j].MatchRune(rune(subject[k])) {
				continue next
			}
		}
		return i
	}
	return len(subject)
}

// findFrom returns capture offsets relative to the original subject.
func (re *mooRegexp) findFrom(subject string, start int) []int {
	loc := re.FindStringSubmatchIndex(subject[start:])
	if start != 0 {
		for j, idx := range loc {
			if idx >= 0 {
				loc[j] += start
			}
		}
	}
	return loc
}

// Inserts only prepend immutable entries and eviction drops all the heads.
// Readers can walk a bucket without holding a lock, including across eviction.
type regexpCacheNode struct {
	key   regexpCacheKey
	entry regexpCacheEntry
	next  *regexpCacheNode
}

var (
	regexpCacheSeed = maphash.MakeSeed()
	regexpCache     [regexpCacheCap]atomic.Pointer[regexpCacheNode]
	regexpCacheMu   sync.Mutex
	regexpCacheLen  int
	// regexpCacheBytes is the summed pattern length of regexpCache's keys.
	regexpCacheBytes int
)

func regexpCacheBucket(key regexpCacheKey) *atomic.Pointer[regexpCacheNode] {
	return &regexpCache[maphash.String(regexpCacheSeed, key.pattern)%regexpCacheCap]
}

func loadRegexpCacheEntry(key regexpCacheKey) (regexpCacheEntry, bool) {
	for node := regexpCacheBucket(key).Load(); node != nil; node = node.next {
		if node.key == key {
			return node.entry, true
		}
	}
	return regexpCacheEntry{}, false
}

func clearRegexpCacheLocked() {
	for i := range regexpCache {
		regexpCache[i].Store(nil)
	}
	regexpCacheLen = 0
	regexpCacheBytes = 0
}

// storeRegexpCacheEntry caches entry under key, dropping the whole cache first
// when it would exceed regexpCacheCap entries or regexpCacheByteCap pattern
// bytes.
func storeRegexpCacheEntry(key regexpCacheKey, entry regexpCacheEntry) {
	size := len(key.pattern)
	if size > regexpCacheByteCap {
		return
	}
	regexpCacheMu.Lock()
	defer regexpCacheMu.Unlock()
	if _, ok := loadRegexpCacheEntry(key); ok {
		// A concurrent miss already stored this key; keep its accounting.
		return
	}
	if regexpCacheLen >= regexpCacheCap || regexpCacheBytes+size > regexpCacheByteCap {
		clearRegexpCacheLocked()
	}
	bucket := regexpCacheBucket(key)
	bucket.Store(&regexpCacheNode{key: key, entry: entry, next: bucket.Load()})
	regexpCacheLen++
	regexpCacheBytes += size
}

// cachedMOOPattern returns the compiled MOO pattern. anchored constrains
// the starting position to byte zero for rmatch's legacy suffix scan.
func cachedMOOPattern(pattern string, caseSensitive, anchored bool) (*mooRegexp, error) {
	key := regexpCacheKey{pattern: pattern, caseSensitive: caseSensitive, anchored: anchored}

	entry, ok := loadRegexpCacheEntry(key)
	if ok {
		return entry.moo, entry.err
	}

	entry = compileMOOPattern(pattern, caseSensitive, anchored)

	storeRegexpCacheEntry(key, entry)

	return entry.moo, entry.err
}

// cachedMOORightmostPattern compiles a regexp that selects the match with the
// greatest starting byte in one pass. The leading greedy wildcard fixes the
// overall match at byte zero while forcing the captured MOO pattern as far
// right as it can go; the caller removes that wrapper capture from the result.
//
// Assertions about the preceding character require this whole-subject
// search even when the suffix scan would be cheaper.
func cachedMOORightmostPattern(pattern string, caseSensitive bool) (*mooRegexp, error) {
	key := regexpCacheKey{pattern: pattern, caseSensitive: caseSensitive, rightmost: true}
	entry, ok := loadRegexpCacheEntry(key)
	if !ok {
		entry = compileMOORightmostPattern(pattern, caseSensitive)
		storeRegexpCacheEntry(key, entry)
	}
	return entry.moo, entry.err
}

func compileMOOPattern(pattern string, caseSensitive, anchored bool) regexpCacheEntry {
	pat, extended, err := translateMOOPattern(pattern, caseSensitive)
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
	if !extended && entry.err == nil {
		if prefix, _ := entry.moo.LiteralPrefix(); anchored || prefix == "" {
			setScanFacts(entry.moo, pat, anchored)
		}
	}
	return entry
}

func compileMOORightmostPattern(pattern string, caseSensitive bool) regexpCacheEntry {
	pat, extended, err := translateMOOPattern(pattern, caseSensitive)
	if err != nil {
		return regexpCacheEntry{err: err}
	}
	pat = "(?m)" + pat
	if !caseSensitive {
		pat = "(?i)" + pat
	}

	if extended && !strings.Contains(pattern, "$") {
		return compileMOORegexp("\\A(?s:.*)(?<rightmost>"+pat+")", true, true)
	}
	analysis := pat
	if extended {
		projected, _, err := translateMOORegexp(pattern, caseSensitive, true)
		if err != nil {
			return regexpCacheEntry{err: err}
		}
		analysis = "(?m)" + projected
	}
	parsed, err := syntax.Parse(analysis, syntax.Perl)
	if err != nil {
		return regexpCacheEntry{err: err}
	}
	if strings.Contains(pattern, "$") {
		prog, err := syntax.Compile(parsed.Simplify())
		if err != nil {
			return regexpCacheEntry{err: err}
		}
		first, atEOL := regexpFirstBytes(prog, true)
		if atEOL && first != nil && !first[0] {
			// Toast's backward search tests the terminating NUL against
			// the start map. When it is excluded, require a character
			// ahead, except at position zero (also tried on empty input).
			return compileMOORegexp("\\A(?s:.*)(?=\\A|(?s:.))(?<rightmost>"+pat+")", true, true)
		}
	}
	if extended {
		return compileMOORegexp("\\A(?s:.*)(?<rightmost>"+pat+")", true, true)
	}
	entry := compileMOORegexp("\\A(?s:.*)("+pat+")", false, false)
	if entry.err != nil || regexpNeedsLeftContext(parsed) {
		return entry
	}
	anchored := compileMOOPattern(pattern, caseSensitive, true)
	if anchored.err != nil {
		return anchored
	}
	entry.moo.anchored = anchored.moo
	return entry
}

// setScanFacts shares the first-byte analysis between forward and backward
// searches. Only rmatch needs bounds to price its anchored attempts.
func setScanFacts(re *mooRegexp, pat string, anchored bool) {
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
	re.firstBytes, _ = regexpFirstBytes(prog, false)
	if anchored {
		re.maxLen = regexpMaxLen(simple)
		re.progLen = len(prog.Inst)
		return
	}
	// Only consecutive rune instructions are unconditionally required.
	// Copy them so the cache doesn't retain the whole second program.
	inst := &prog.Inst[prog.Start]
	if inst.Op == syntax.InstRune || inst.Op == syntax.InstRune1 {
		for range 2 {
			inst = &prog.Inst[inst.Out]
			if inst.Op != syntax.InstRune {
				break
			}
			re.follow = append(re.follow, *inst)
		}
	}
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
// In reverse mode $ contributes a newline to the start map and ends that
// path. Reaching InstMatch by another path disables the map altogether.
func regexpFirstBytes(prog *syntax.Prog, reverse bool) (*[256]bool, bool) {
	atEOL := false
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
			if reverse && inst.Op == syntax.InstEmptyWidth && syntax.EmptyOp(inst.Arg)&syntax.EmptyEndLine != 0 {
				first['\n'] = true
				atEOL = true
				continue
			}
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
			return nil, false
		}
	}
	return &first, atEOL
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

func regexpNeedsLeftContext(re *syntax.Regexp) bool {
	switch re.Op {
	case syntax.OpBeginLine, syntax.OpBeginText, syntax.OpWordBoundary, syntax.OpNoWordBoundary:
		return true
	}
	for _, sub := range re.Sub {
		if regexpNeedsLeftContext(sub) {
			return true
		}
	}
	return false
}

func resetRegexpCacheForTest() {
	regexpCacheMu.Lock()
	clearRegexpCacheLocked()
	regexpCacheMu.Unlock()
}

func regexpCacheBytesForTest() int {
	regexpCacheMu.Lock()
	defer regexpCacheMu.Unlock()
	return regexpCacheBytes
}

func regexpCacheLenForTest() int {
	regexpCacheMu.Lock()
	defer regexpCacheMu.Unlock()
	return regexpCacheLen
}
