package builtins

import (
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/MongooseMoo/barn/types"
	"github.com/dlclark/regexp2"
)

func builtinPcreMatch(ctx *Execution, args []types.Value) types.Result {
	subject := args[0]
	pattern := args[1]
	ok1 := subject.Type() == types.TYPE_STR
	ok2 := pattern.Type() == types.TYPE_STR
	if !ok1 || !ok2 {
		return types.Err(types.E_TYPE)
	}
	if pattern.Str() == "" {
		return types.Err(types.E_INVARG)
	}

	caseMatters := false
	if len(args) >= 3 {
		caseMatters = args[2].Truthy()
	}
	findAll := true
	if len(args) == 4 {
		findAll = args[3].Truthy()
	}

	deadline := time.Now().Add(pcreMatchTimeout)
	re, err := cachedPCREPattern(pattern.Str(), caseMatters)
	ctx.Session.runtime.pcre.recordLookup(pattern.Str(), caseMatters, err == nil)
	if err != nil {
		return types.Err(types.E_INVARG)
	}
	// An empty subject always yields no matches (Toast returns {}), even for
	// patterns that match the empty string like ".*" or "^$". Toast's match loop
	// is `while (offset < subject_length)` (toaststunt/src/pcre_moo.cc:208); with
	// subject_length == 0 the loop body never runs and ret stays new_list(0).
	// Toast checks the empty pattern and compiles (and caches) the pattern
	// first. Corroborated by conformance test pcre_match_empty_subject
	// (moo-conformance-tests .../builtins/pcre.yaml:201-205 -> value: []).
	if subject.Str() == "" {
		if time.Until(deadline) <= 0 {
			return types.Err(types.E_INVARG)
		}
		return types.Ok(types.NewEmptyList())
	}
	return pcreMatch(ctx, re, subject, findAll, deadline)
}

// A short literal or ASCII scan shares a clock check with the adjacent
// operation. Long scans, regex execution and final results retain checks
// against the original absolute deadline.
const pcreShortScan = 256

// pcreMatch runs pcre_match's match loop for a non-empty subject.
func pcreMatch(ctx *Execution, re *pcrePattern, subject types.Value, findAll bool, deadline time.Time) types.Result {
	text := subject.Str()
	if len(text) > pcreShortScan && time.Until(deadline) <= 0 {
		return types.Err(types.E_INVARG)
	}
	ascii := pcreIsASCII(text)
	newline := ascii && (re.prefilterDollar || re.re2Dollar) && strings.IndexByte(text, '\n') >= 0
	// firstStart is where the first search begins.
	firstStart := 0
	prefiltered := ascii && re.prefilter != nil && (!re.prefilterDollar || !newline)
	if prefiltered {
		// The prefilter matches wherever the pattern does, so no match starts
		// before the prefilter's leftmost match.
		var first []int
		if pcreHasLiteral(text, re.prefilterLiterals) {
			if time.Until(deadline) <= 0 {
				return types.Err(types.E_INVARG)
			}
			first = re.prefilter.FindStringIndex(text)
		}
		if time.Until(deadline) <= 0 {
			return types.Err(types.E_INVARG)
		}
		if first == nil {
			return types.Ok(types.NewEmptyList())
		}
		firstStart = first[0]
	}
	useRE2 := ascii && re.re2 != nil && (!re.re2Dollar || !newline)

	// Character positions are byte offsets when every character is one byte.
	var offsets []int
	mapped := text
	charLen := len(text)
	if !ascii {
		if time.Until(deadline) <= 0 {
			return types.Err(types.E_INVARG)
		}
		var ok bool
		if mapped, ok = pcreSubjectRunes(text); !ok || time.Until(deadline) <= 0 {
			return types.Err(types.E_INVARG)
		}
		if !subject.StrIsSingleByte() {
			offsets = pcreByteOffsets(text)
		}
	}

	var out []types.Value
	listLimit := ctx.Session.ListValueLimitForTask(ctx.Context)
	remaining := listLimit - types.ListBytes(nil)
	var runes []rune
	var loc []int
	var entryPairsBuf [8][2]types.Value
	var entryPairs [][2]types.Value
	if len(re.groupKeys) <= len(entryPairsBuf) {
		entryPairs = entryPairsBuf[:0]
	} else {
		entryPairs = make([][2]types.Value, 0, len(re.groupKeys))
	}
	var maxLoops uint32
	// Toast resumes each pass at the end of the previous match
	// (`offset = ovector[1]`, pcre_moo.cc:306) while `offset < subject_length`
	// (pcre_moo.cc:203). Unlike regexp2's FindNextMatch it never steps past an
	// empty match, so an empty match before the end of the subject matches
	// again at the same place until the pass limit raises E_MAXREC, and no pass
	// starts at the end of the subject.
	for loops, start := uint32(1), firstStart; ; loops++ {
		if time.Until(deadline) <= 0 {
			return types.Err(types.E_INVARG)
		}
		if useRE2 && start > 0 && re.re2Contextual {
			// ^, \A, \b and \B look at the text before the search start,
			// which a sliced subject loses; regexp2 sees the whole subject.
			useRE2 = false
		}
		if useRE2 {
			searchStart := start
			usePrefix := len(re.re2Prefix.s) > 0 && !re.re2Contextual
			if usePrefix {
				idx := pcreIndexLiteral(text[start:], re.re2Prefix)
				if idx < 0 {
					break
				}
				searchStart = start + idx
			} else if len(re.re2Literals) > 0 && !pcreHasLiteral(text[start:], re.re2Literals) {
				break
			}
			if len(text)-start > pcreShortScan && (usePrefix || len(re.re2Literals) > 0) && time.Until(deadline) <= 0 {
				return types.Err(types.E_INVARG)
			}
			loc = re.re2.FindStringSubmatchIndex(text[searchStart:])
			if loc == nil {
				break
			}
			if searchStart > 0 {
				for i, v := range loc {
					if v >= 0 {
						loc[i] = v + searchStart
					}
				}
			}
		} else {
			if runes == nil {
				runes = []rune(mapped)
				charLen = len(runes)
				if time.Until(deadline) <= 0 {
					return types.Err(types.E_INVARG)
				}
			}
			m, err := re.re.FindRunesMatchStartingAt(runes, start)
			if err != nil {
				// A match-limit/timeout failure is Toast's E_INVARG raise.
				return types.Err(types.E_INVARG)
			}
			if m == nil {
				break
			}
			loc = pcreMatchLocations(re, m, loc)
		}
		if time.Until(deadline) <= 0 {
			return types.Err(types.E_INVARG)
		}
		// The limit is at least pcreMatchMinLoops, so the option is read only
		// once a call reaches that many passes.
		if loops >= pcreMatchMinLoops {
			if maxLoops == 0 {
				maxLoops = pcreMatchMaxIterations(ctx)
			}
			if loops >= maxLoops {
				return pcreTooManyIterations(loops)
			}
		}
		entryPairs = entryPairs[:0]
		for i, key := range re.groupKeys {
			groupStart, groupEnd := loc[2*i], loc[2*i+1]
			// Only named captures appear when they did not participate.
			if groupStart < 0 && i > 0 && re.groups[i-1] == "" {
				continue
			}
			entryPairs = append(entryPairs, [2]types.Value{key, buildPcreCapture(text, offsets, groupStart, groupEnd)})
		}
		matchMap := types.NewMap(entryPairs)
		size := 0
		if listLimit > 0 {
			size = types.ValueBytes(matchMap)
			if size > remaining {
				return ctx.spaceResult()
			}
			remaining -= size
		}
		if !findAll {
			if time.Until(deadline) <= 0 {
				return types.Err(types.E_INVARG)
			}
			return types.Ok(types.NewSingletonList(matchMap))
		}
		out = append(out, matchMap)
		end := loc[1]
		if end >= charLen {
			break
		}
		if prefiltered && !pcreHasLiteral(text[end:], re.prefilterLiterals) {
			// A later match would lie in text[end:] and contain a literal.
			break
		}
		if end == start {
			// An empty match at the search start: every later pass is the same
			// search from the same offset and finds the same match, so the
			// outcome is known without running them. Passes up to the limit
			// would each add a copy of matchMap, and the limit pass raises.
			if maxLoops == 0 {
				maxLoops = pcreMatchMaxIterations(ctx)
			}
			if listLimit > 0 && int64(maxLoops-1-loops) > int64(remaining/size) {
				return ctx.spaceResult()
			}
			return pcreTooManyIterations(maxLoops)
		}
		start = end
	}
	if time.Until(deadline) <= 0 {
		return types.Err(types.E_INVARG)
	}
	if len(out) == 0 {
		return types.Ok(types.NewEmptyList())
	}
	if len(out) == 1 {
		return types.Ok(types.NewSingletonList(out[0]))
	}
	return types.Ok(types.NewList(out))
}

// pcreIsASCII reports whether every byte of s is ASCII.
func pcreIsASCII(s string) bool {
	i := 0
	for ; i+8 <= len(s); i += 8 {
		if (s[i]|s[i+1]|s[i+2]|s[i+3]|s[i+4]|s[i+5]|s[i+6]|s[i+7])&utf8.RuneSelf != 0 {
			return false
		}
	}
	for ; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// pcreMatchLocations writes m's group 0 and capture groups, in PCRE
// numbering, as character start/end pairs into loc, -1 for a group that did
// not participate. It reuses loc's storage.
func pcreMatchLocations(re *pcrePattern, m *regexp2.Match, loc []int) []int {
	loc = loc[:0]
	loc = appendPcreGroup(loc, &m.Group)
	unnamed := 0
	for i, name := range re.groups {
		var g *regexp2.Group
		if re.sequentialGroups {
			g = m.GroupByNumber(i + 1)
		} else if name == "" {
			unnamed++
			g = m.GroupByNumber(unnamed)
		} else {
			g = m.GroupByName(name)
		}
		loc = appendPcreGroup(loc, g)
	}
	return loc
}

func appendPcreGroup(loc []int, g *regexp2.Group) []int {
	if g == nil || len(g.Captures) == 0 {
		return append(loc, -1, -1)
	}
	return append(loc, g.Index, g.Index+g.Length)
}

// Toast's bf_pcre_match counts every pass of its match loop against
// $server_options.pcre_match_max_iterations (pcre_moo.cc:198-202): default
// DEFAULT_LOOPS, at least 100, at most 100000000. Toast assigns the option's
// C int to an unsigned int, so a negative option wraps and takes the maximum.
const (
	pcreMatchDefaultLoops = 1000
	pcreMatchMinLoops     = 100
	pcreMatchMaxLoops     = 100000000
)

func pcreMatchMaxIterations(ctx *Execution) uint32 {
	loops := uint32(serverIntOption(ctx, "pcre_match_max_iterations", pcreMatchDefaultLoops))
	return min(max(loops, pcreMatchMinLoops), pcreMatchMaxLoops)
}

// pcreTooManyIterations is Toast's raise when a pass of the match loop finds a
// match and the pass count has reached the limit (pcre_moo.cc:226-233). It
// comes before that match is added, so limit-1 matches is the most a call
// returns.
func pcreTooManyIterations(loops uint32) types.Result {
	message := "Too many iterations of matching loop: " + strconv.FormatUint(uint64(loops), 10)
	return types.Result{
		Flow:  types.FlowException,
		Error: types.E_MAXREC,
		Val:   types.NewList([]types.Value{types.NewErr(types.E_MAXREC), types.NewStr(message), types.NewInt(0)}),
	}
}

// pcreByteOffsets maps regexp2's rune indices, which are MOO character
// positions, to byte offsets for cutting the matched text. It returns nil for
// pure-ASCII subjects, where the two coincide.
func pcreByteOffsets(text string) []int {
	if utf8.RuneCountInString(text) == len(text) {
		return nil
	}
	offsets := make([]int, 0, len(text)+1)
	for i := range text {
		offsets = append(offsets, i)
	}
	return append(offsets, len(text))
}

// regexp2 decodes its input to runes, turning every invalid UTF-8 byte into
// U+FFFD. pcreSubjectRunes instead maps each invalid byte b to base+b, where
// base starts a 256-rune private-use block the subject does not use, so an
// invalid byte matches only itself. Each invalid byte stays one rune, one
// character, and callers cut matched text from the original subject.
func pcreSubjectRunes(subject string) (mapped string, ok bool) {
	if utf8.ValidString(subject) {
		return subject, true
	}
	const firstBlock, lastBlock = 0xf0000 >> 8, 0x10ff00 >> 8
	var used [lastBlock - firstBlock + 1]bool
	for _, r := range subject {
		if b := int(r >> 8); b >= firstBlock && b <= lastBlock {
			used[b-firstBlock] = true
		}
	}
	for i, taken := range used {
		if taken {
			continue
		}
		base := rune((firstBlock + i) << 8)
		var out strings.Builder
		out.Grow(len(subject) + len(subject)/2)
		for j := 0; j < len(subject); {
			r, size := utf8.DecodeRuneInString(subject[j:])
			if r == utf8.RuneError && size == 1 {
				out.WriteRune(base + rune(subject[j]))
			} else {
				out.WriteString(subject[j : j+size])
			}
			j += size
		}
		return out.String(), true
	}
	return "", false
}

var (
	pcreMatchKey    = types.NewStr("match")
	pcrePositionKey = types.NewStr("position")
)

// buildPcreCapture returns one group's {"match" -> text, "position" -> {start,
// end}} map from its character positions; start is -1 when the group did not
// participate.
func buildPcreCapture(subject string, offsets []int, start, end int) types.Value {
	if start < 0 {
		return types.NewCaptureMap(pcreMatchKey, "", pcrePositionKey, 0, -1, true)
	}
	byteStart, byteEnd := start, end
	if offsets != nil {
		byteStart, byteEnd = offsets[start], offsets[end]
	}
	// 1-based inclusive character positions.
	return types.NewCaptureMap(pcreMatchKey, subject[byteStart:byteEnd], pcrePositionKey, int64(start+1), int64(end), true)
}

func builtinPcreReplace(ctx *Execution, args []types.Value) types.Result {
	subject := args[0]
	spec := args[1]
	ok1 := subject.Type() == types.TYPE_STR
	ok2 := spec.Type() == types.TYPE_STR
	if !ok1 || !ok2 {
		return types.Err(types.E_TYPE)
	}

	return pcreReplaceSpec(ctx, subject.Str(), spec.Str(), time.Now().Add(pcreMatchTimeout))
}

func pcreReplaceSpec(ctx *Execution, subject, spec string, deadline time.Time) types.Result {
	pattern, replacement, flags, ok := parseSedReplaceSpec(spec)
	if !ok || pattern == "" {
		return types.Err(types.E_INVARG)
	}

	global := false
	caseInsensitive := false
	ungreedy := false
	trivial := false
	var options strings.Builder
	for _, flag := range flags {
		switch flag {
		case 'g':
			global = true
		case 'i':
			caseInsensitive = true
		case 'm', 's', 'x':
			options.WriteRune(flag)
		case 'U':
			ungreedy = true
		case 'T':
			trivial = true
		default:
			return types.Err(types.E_INVARG)
		}
	}

	if options.Len() > 0 {
		pattern = "(?" + options.String() + ")" + pattern
	}
	if time.Until(deadline) <= 0 {
		return types.Err(types.E_INVARG)
	}
	re, err := cachedPCREPatternWithMode(pattern, !caseInsensitive, ungreedy)
	if err != nil || len(replacement) > pcreShortScan && time.Until(deadline) <= 0 {
		return types.Err(types.E_INVARG)
	}

	var parts []pcrsPart
	if trivial || !strings.ContainsAny(replacement, "$\\") {
		parts = []pcrsPart{{text: replacement, group: -1}}
	} else {
		parts, ok = parsePcrsReplacement(replacement, len(re.groups))
		if !ok {
			return types.Err(types.E_INVARG)
		}
	}
	if ctx == nil || ctx.Session == nil {
		return types.Err(types.E_INVARG)
	}

	return pcreReplace(ctx, re, subject, parts, global, deadline)
}

func pcreReplace(ctx *Execution, re *pcrePattern, source string, parts []pcrsPart, global bool, deadline time.Time) types.Result {
	if len(source) > pcreShortScan && time.Until(deadline) <= 0 {
		return types.Err(types.E_INVARG)
	}
	if pcreIsASCII(source) {
		newline := (re.re2Dollar || re.prefilterDollar) && strings.IndexByte(source, '\n') >= 0
		if re.re2 != nil && (!re.re2Dollar || !newline) {
			if !pcreHasLiteral(source, re.re2Literals) {
				return pcreReplaceResult(ctx, source, deadline)
			}
			// A subsequent search on a suffix loses left context, and the
			// existing regexp2 restart rules handle zero-width matches.
			if !re.re2Nullable && (!global || !re.re2Contextual) {
				return pcreReplaceRE2(ctx, re, source, parts, global, deadline)
			}
		}
		if re.prefilter != nil && (!re.prefilterDollar || !newline) {
			if len(source) > pcreShortScan && time.Until(deadline) <= 0 {
				return types.Err(types.E_INVARG)
			}
			if !pcreHasLiteral(source, re.prefilterLiterals) {
				return pcreReplaceResult(ctx, source, deadline)
			}
			if time.Until(deadline) <= 0 {
				return types.Err(types.E_INVARG)
			}
			if !re.prefilter.MatchString(source) {
				return pcreReplaceResult(ctx, source, deadline)
			}
		}
		return pcreReplaceRegexp2(ctx, re, source, source, nil, parts, global, deadline)
	}
	if time.Until(deadline) <= 0 {
		return types.Err(types.E_INVARG)
	}
	text, ok := pcreSubjectRunes(source)
	if !ok || time.Until(deadline) <= 0 {
		return types.Err(types.E_INVARG)
	}
	return pcreReplaceRegexp2(ctx, re, source, text, pcreByteOffsets(source), parts, global, deadline)
}

func growPcreOutput(out *strings.Builder, size, limit int) {
	if limit > 0 {
		size = min(size, limit)
	}
	out.Grow(size)
}

func pcreReplaceRE2(ctx *Execution, re *pcrePattern, source string, parts []pcrsPart, global bool, deadline time.Time) types.Result {
	var out strings.Builder
	limit := ctx.Session.maxStringConcatFor(ctx.Context)
	last := 0
	for {
		if time.Until(deadline) <= 0 {
			return types.Err(types.E_INVARG)
		}
		search := last
		if len(re.re2Prefix.s) > 0 {
			skip := pcreIndexLiteral(source[search:], re.re2Prefix)
			if skip < 0 {
				break
			}
			search += skip
			if len(source)-last > pcreShortScan && time.Until(deadline) <= 0 {
				return types.Err(types.E_INVARG)
			}
		}
		loc := re.re2.FindStringSubmatchIndex(source[search:])
		if loc == nil {
			break
		}
		if time.Until(deadline) <= 0 {
			return types.Err(types.E_INVARG)
		}
		if last == 0 {
			growPcreOutput(&out, len(source), limit)
		}
		out.WriteString(source[last : search+loc[0]])
		for _, part := range parts {
			out.WriteString(part.text)
			if i := part.group * 2; i >= 0 && i+1 < len(loc) && loc[i] >= 0 {
				out.WriteString(source[search+loc[i] : search+loc[i+1]])
			}
		}
		if limit > 0 && out.Len() > limit {
			return ctx.spaceResult()
		}
		last = search + loc[1]
		if !global || last == len(source) {
			break
		}
	}
	if last == 0 {
		return pcreReplaceResult(ctx, source, deadline)
	}
	out.WriteString(source[last:])
	return pcreReplaceResult(ctx, out.String(), deadline)
}

func pcreReplaceRegexp2(ctx *Execution, re *pcrePattern, source, text string, offsets []int, parts []pcrsPart, global bool, deadline time.Time) types.Result {
	byteAt := func(i int) int {
		if offsets == nil {
			return i
		}
		return offsets[i]
	}
	// Build from the original bytes, so invalid UTF-8 needs no restoring and
	// the string limit applies as the result grows, not after an unbounded
	// result has been built.
	var out strings.Builder
	if time.Until(deadline) <= 0 {
		return types.Err(types.E_INVARG)
	}
	last := 0
	m, merr := re.re.FindStringMatch(text)
	if merr != nil {
		return types.Err(types.E_INVARG)
	}
	if m == nil {
		return pcreReplaceResult(ctx, source, deadline)
	}
	limit := ctx.Session.maxStringConcatFor(ctx.Context)
	growPcreOutput(&out, len(source), limit)
	for m != nil && merr == nil {
		if time.Until(deadline) <= 0 {
			return types.Err(types.E_INVARG)
		}
		start := byteAt(m.Index)
		out.WriteString(source[last:start])
		for _, part := range parts {
			out.WriteString(part.text)
			if part.group < 0 {
				continue
			}
			if g := pcreGroupByNumber(re, m, part.group); g != nil && len(g.Captures) > 0 {
				out.WriteString(source[byteAt(g.Index):byteAt(g.Index+g.Length)])
			}
		}
		if limit > 0 && out.Len() > limit {
			return ctx.spaceResult()
		}
		last = byteAt(m.Index + m.Length)
		if !global {
			break
		}
		if time.Until(deadline) <= 0 {
			return types.Err(types.E_INVARG)
		}
		m, merr = re.re.FindNextMatch(m)
	}
	if merr != nil || time.Until(deadline) <= 0 {
		return types.Err(types.E_INVARG)
	}
	out.WriteString(source[last:])
	return pcreReplaceResult(ctx, out.String(), deadline)
}

func pcreReplaceResult(ctx *Execution, result string, deadline time.Time) types.Result {
	if time.Until(deadline) <= 0 {
		return types.Err(types.E_INVARG)
	}
	result, _, _ = strings.Cut(result, "\x00")
	if errCode := ctx.Session.CheckStringLengthForTask(ctx.Context, len(result)); errCode != types.E_NONE {
		return ctx.spaceResult()
	}
	if len(result) > pcreShortScan && time.Until(deadline) <= 0 {
		return types.Err(types.E_INVARG)
	}
	for i := 0; i < len(result); i++ {
		if result[i] < 0x20 || result[i] >= 0x7f {
			clean := []byte(result)
			for j := i; j < len(clean); j++ {
				if clean[j] < 0x20 || clean[j] >= 0x7f {
					clean[j] = ' '
				}
			}
			result = string(clean)
			break
		}
	}
	if time.Until(deadline) <= 0 {
		return types.Err(types.E_INVARG)
	}
	return types.Ok(types.NewStr(result))
}

// pcrsPart is one literal run of a replacement template followed by the
// capture group it references, or by nothing when group is -1.
type pcrsPart struct {
	text  string
	group int
}

// Toast's pcre_replace runs pcrs (src/dependencies/pcrs.c). Its template
// compiler (pcrs_compile_replacement, pcrs.c:309-371) recognises $N (all the
// digits, an error when N exceeds the pattern's capture count), $& (group 0),
// $+ (the highest-numbered group) and $` / $'; any other '$' is a plain
// character, so "$_", "$$" and "${name}" are literal text. A template may
// reference at most PCRS_MAX_SUBMATCHES-1 (32) groups. pcrs_execute
// (pcrs.c:900-916) copies $` and $' only when their slot number (33, 34) is
// below the match's submatch count, which it never is, so they insert nothing.
const pcrsMaxSubmatches = 33

func parsePcrsReplacement(replacement string, captureCount int) ([]pcrsPart, bool) {
	var parts []pcrsPart
	var lit strings.Builder
	for i := 0; i < len(replacement); {
		if replacement[i] == '\\' {
			i++
			if i == len(replacement) {
				break
			}
			if replacement[i] == 'x' && i+2 < len(replacement) &&
				isHexDigit(replacement[i+1]) && isHexDigit(replacement[i+2]) {
				n, _ := strconv.ParseUint(replacement[i+1:i+3], 16, 8)
				lit.WriteByte(byte(n))
				i += 3
				continue
			}
			escaped := replacement[i]
			switch escaped {
			case 't':
				escaped = '\t'
			case 'n':
				escaped = '\n'
			case 'r':
				escaped = '\r'
			case 'f':
				escaped = '\f'
			case 'a':
				escaped = '\a'
			case 'e':
				escaped = 27
			case '0':
				escaped = 0
			}
			lit.WriteByte(escaped)
			i++
			continue
		}
		if replacement[i] != '$' || i+1 >= len(replacement) {
			lit.WriteByte(replacement[i])
			i++
			continue
		}
		var group int
		next := replacement[i+1]
		switch {
		case next >= '0' && next <= '9':
			n, j := 0, i+1
			for ; j < len(replacement) && replacement[j] >= '0' && replacement[j] <= '9'; j++ {
				if n <= captureCount {
					n = n*10 + int(replacement[j]-'0')
				}
			}
			if n > captureCount || n >= pcrsMaxSubmatches+2 {
				return nil, false
			}
			group, i = n, j
		case next == '&':
			group, i = 0, i+2
		case next == '+':
			group, i = captureCount, i+2
		case next == '`' || next == '\'':
			group, i = pcrsMaxSubmatches, i+2
		default:
			lit.WriteByte('$')
			i++
			continue
		}
		if len(parts) >= pcrsMaxSubmatches-1 {
			return nil, false
		}
		if group >= pcrsMaxSubmatches {
			group = -1 // pcrs copies nothing for these slots
		}
		parts = append(parts, pcrsPart{text: lit.String(), group: group})
		lit.Reset()
	}
	return append(parts, pcrsPart{text: lit.String(), group: -1}), true
}

// pcreGroupByNumber returns PCRE capture group n of m. regexp2 numbers named
// groups after the unnamed ones, so a PCRE number is mapped through the
// pattern's group list, as pcre_match does.
func pcreGroupByNumber(re *pcrePattern, m *regexp2.Match, n int) *regexp2.Group {
	if n == 0 {
		return &m.Group
	}
	if n > len(re.groups) {
		return nil
	}
	if re.sequentialGroups {
		return m.GroupByNumber(n)
	}
	if name := re.groups[n-1]; name != "" {
		return m.GroupByName(name)
	}
	unnamed := 0
	for _, name := range re.groups[:n] {
		if name == "" {
			unnamed++
		}
	}
	return m.GroupByNumber(unnamed)
}

func parseSedReplaceSpec(spec string) (pattern, replacement, flags string, ok bool) {
	if len(spec) < 4 || spec[0] != 's' {
		return "", "", "", false
	}
	delim := spec[1]
	pattern, next, ok := readDelimited(spec, 2, delim)
	if !ok {
		return "", "", "", false
	}
	replacement, next, ok = readDelimited(spec, next, delim)
	if !ok {
		return "", "", "", false
	}
	return pattern, replacement, spec[next:], true
}

// Keep backslashes for the pattern and replacement parsers except when they quote the delimiter.
func readDelimited(s string, start int, delim byte) (string, int, bool) {
	var out strings.Builder
	for i := start; i < len(s); i++ {
		ch := s[i]
		if ch == delim {
			return out.String(), i + 1, true
		}
		if ch == '\\' {
			if i+1 >= len(s) {
				return "", 0, false
			}
			next := s[i+1]
			if next == delim {
				out.WriteByte(next)
			} else {
				out.WriteByte('\\')
				out.WriteByte(next)
			}
			i++
			continue
		}
		out.WriteByte(ch)
	}
	return "", 0, false
}

// Toast keeps a process-wide pattern cache (pcre_pattern_cache, pcre_moo.cc)
// filled by get_pcre (pcre_moo.cc:59-125), which pcre_match() and SQLite
// REGEXP call; pcre_replace() compiles through pcrs and never touches it.
// Barn compiles through cachedPCREPattern; each session tracks its own lookup
// statistics for pcre_cache_stats(). An entry is keyed by pattern and case option.
// A hit adds one to the entry's unsigned int hit count. A miss on a full cache
// (PCRE_PATTERN_CACHE_SIZE, options.h:277) first evicts the first entry, in
// iteration order, with the fewest hits; the new entry is then added with 0
// hits only if the pattern compiled.
//
// Toast iterates a libstdc++ unordered_map, which links a node inserted into an
// empty bucket at the front of the list, so while no two patterns share a
// bucket it iterates newest first. Barn keeps newest first; Toast's order after
// bucket collisions and rehashes is not reproduced.
const pcrePatternCacheSize = 20

type pcreCacheEntry struct {
	pattern  string
	caseless bool
	hits     uint32
}

type pcreStatsCache struct {
	mu      sync.RWMutex
	entries []pcreCacheEntry // newest first
}

// recordLookup records one get_pcre call for pattern; compiled
// reports whether the pattern compiled.
func (pcreCache *pcreStatsCache) recordLookup(pattern string, caseSensitive, compiled bool) {
	caseless := !caseSensitive
	// During eviction skip the speculative scan and join the queued writers.
	if pcreCache.mu.TryRLock() {
		for i := range pcreCache.entries {
			e := &pcreCache.entries[i]
			if e.caseless == caseless && e.pattern == pattern {
				atomic.AddUint32(&e.hits, 1)
				pcreCache.mu.RUnlock()
				return
			}
		}
		pcreCache.mu.RUnlock()
	}
	pcreCache.mu.Lock()
	defer pcreCache.mu.Unlock()
	// One pass finds a hit or the first least-used entry. Eviction and
	// hit counts share the same order, even during continuous churn.
	entries := pcreCache.entries
	victim := 0
	for i := range entries {
		e := &entries[i]
		if e.caseless == caseless && e.pattern == pattern {
			e.hits++
			return
		}
		if e.hits < entries[victim].hits {
			victim = i
		}
	}
	if len(entries) < pcrePatternCacheSize {
		if !compiled {
			return
		}
		victim = len(entries)
		entries = append(entries, pcreCacheEntry{})
	}
	if compiled {
		copy(entries[1:victim+1], entries[:victim])
		entries[0] = pcreCacheEntry{pattern: pattern, caseless: caseless}
	} else {
		entries = append(entries[:victim], entries[victim+1:]...)
	}
	pcreCache.entries = entries
}

func builtinPcreCacheStats(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}
	pcreCache := &ctx.Session.runtime.pcre
	var snapshot [pcrePatternCacheSize]pcreCacheEntry
	pcreCache.mu.Lock()
	n := copy(snapshot[:], pcreCache.entries)
	pcreCache.mu.Unlock()
	out := make([]types.Value, n)
	for i, e := range snapshot[:n] {
		out[i] = types.NewList2(types.NewStr(e.pattern), types.NewInt(int64(e.hits)))
	}
	return types.Ok(types.NewList(out))
}

func pcreDescriptors() []Descriptor {
	return []Descriptor{
		function("pcre_cache_stats", Ambient, builtinPcreCacheStats, 0, 0),
		function("pcre_match", Ambient, builtinPcreMatch, 2, 4, 2, 2, argFlag, argFlag),
		function("pcre_replace", Ambient, builtinPcreReplace, 2, 2, 2, 2),
	}
}
