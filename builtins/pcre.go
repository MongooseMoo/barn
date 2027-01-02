package builtins

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/MongooseMoo/barn/types"
	"github.com/go-regexp/pcre2"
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
	options, ascii := classifyPCREText(subject.Str())
	re, err := cachedPCREPatternWithOptions(pattern.Str(), caseMatters, options)
	ctx.Session.runtime.pcre.recordLookup(pattern.Str(), caseMatters, err == nil)
	if err != nil {
		return pcreInvalid(err.Error())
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
	return pcreMatchClassified(ctx, re, subject, findAll, deadline, ascii)
}

// A short literal or ASCII scan shares a clock check with the adjacent
// operation. Long scans, regex execution and final results retain checks
// against the original absolute deadline.
const pcreShortScan = 256

// pcreMatch runs pcre_match's match loop for a non-empty subject.
func pcreMatch(ctx *Execution, re *pcrePattern, subject types.Value, findAll bool, deadline time.Time) types.Result {
	return pcreMatchClassified(ctx, re, subject, findAll, deadline, pcreIsASCII(subject.Str()))
}

func pcreMatchClassified(ctx *Execution, re *pcrePattern, subject types.Value, findAll bool, deadline time.Time, ascii bool) types.Result {
	text := subject.Str()
	if len(text) > pcreShortScan && time.Until(deadline) <= 0 {
		return types.Err(types.E_INVARG)
	}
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

	var offsets []int
	if !ascii && !subject.StrIsSingleByte() {
		offsets = types.CharOffsets(text)
	}

	var out []types.Value
	listLimit := ctx.Session.ListValueLimitForTask(ctx.Context)
	remaining := listLimit - types.ListBytes(nil)
	search := pcreSearch{deadline: deadline}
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
	// (pcre_moo.cc:203). Toast never steps past an
	// empty match, so an empty match before the end of the subject matches
	// again at the same place until the pass limit raises E_MAXREC, and no pass
	// starts at the end of the subject.
	for loops, start := uint32(1), firstStart; ; loops++ {
		if time.Until(deadline) <= 0 {
			return types.Err(types.E_INVARG)
		}
		if useRE2 && start > 0 && re.re2Contextual {
			// ^, \A, \b and \B look at the text before the search start,
			// which a sliced subject loses. PCRE2 sees the whole subject.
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
		}
		// Before predicting repeated empty matches, confirm this pass with
		// PCRE2. It can hit its match limit before reaching the empty branch.
		if !useRE2 || (findAll && loc[1] == start) {
			var rc int
			loc, rc = search.find(re, text, start)
			if rc == pcre2.PCRE2_ERROR_NOMATCH {
				break
			}
			if rc < 0 {
				return pcreInvalid(fmt.Sprintf("pcre2_match returned error: %s (%d)", pcre2.GetErrorMessage(rc), rc))
			}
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
		if end >= len(text) {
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

func pcreInvalid(message string) types.Result {
	return types.Raise(types.NewErr(types.E_INVARG), message, types.NewInt(0))
}

// Keep Barn's character semantics for UTF-8 text. Byte strings (including
// legacy invalid UTF-8) need the 8-bit engine without UTF validation.
func pcreTextOptions(text string) uint32 {
	options, _ := classifyPCREText(text)
	return options
}

// ASCII and malformed UTF-8 both use byte mode, but only ASCII can
// take the RE2 path. Keep that distinction when consulting the cache.
func classifyPCREText(text string) (options uint32, ascii bool) {
	if pcreIsASCII(text) {
		return 0, true
	}
	if utf8.ValidString(text) {
		return pcre2.PCRE2_UTF, false
	}
	return 0, false
}

// A global search reuses its subject and capture storage. Both engines
// report byte ranges, with -1 for nonparticipating groups.
type pcreSearch struct {
	deadline time.Time // zero for no deadline
	text     string
	subject  []byte
	data     *pcre2.MatchData
	loc      []int
	// goSubject is subject as Go's regexp must see it, once a search needs it.
	goSubject []byte
}

func (s *pcreSearch) find(re *pcrePattern, text string, start int) ([]int, int) {
	if s.data == nil {
		s.data = pcre2.NewMatchData(re.code)
		s.text, s.subject = text, []byte(text)
		s.loc = make([]int, len(s.data.Ovector()))
	}
	limits := pcreMatchContext
	if re.startsIndependent {
		limits = pcreQuickContext
	}
	rc := pcre2.Match(re.code, s.subject, uint64(start), 0, s.data, limits)
	if rc == pcre2.PCRE2_ERROR_MATCHLIMIT && re.startsIndependent {
		rc = s.findByStart(re, start)
	}
	if rc < 0 {
		return nil, rc
	}
	for i, v := range s.data.Ovector() {
		s.loc[i] = int(v)
	}
	return s.loc, rc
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

var (
	pcreMatchKey    = types.NewStr("match")
	pcrePositionKey = types.NewStr("position")
)

// buildPcreCapture returns one group's {"match" -> text, "position" -> {start,
// end}} map. Convert byte offsets only when reporting MOO positions.
func buildPcreCapture(subject string, offsets []int, start, end int) types.Value {
	if start < 0 {
		return types.NewCaptureMap(pcreMatchKey, "", pcrePositionKey, 0, -1, true)
	}
	match := subject[start:end]
	if offsets != nil {
		start, _ = slices.BinarySearch(offsets, start)
		end, _ = slices.BinarySearch(offsets, end)
	}
	return types.NewCaptureMap(pcreMatchKey, match, pcrePositionKey, int64(start+1), int64(end), true)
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
	if !ok {
		return pcreInvalid("Compile error:  (pcrs:) Syntax error while parsing command (-301)")
	}

	global, caseInsensitive, trivial := false, false, false
	options := pcreTextOptions(subject)
	// pcrs_parse_perl_options ignores unrecognized flags. D marks a dynamic
	// job but has no effect on pcrs_execute, and e and o are no-ops.
	for _, flag := range flags {
		switch flag {
		case 'g':
			global = true
		case 'i':
			caseInsensitive = true
		case 'm':
			options |= pcre2.PCRE2_MULTILINE
		case 's':
			options |= pcre2.PCRE2_DOTALL
		case 'x':
			options |= pcre2.PCRE2_EXTENDED
		case 'U':
			options |= pcre2.PCRE2_UNGREEDY
		case 'T':
			trivial = true
		}
	}

	if time.Until(deadline) <= 0 {
		return types.Err(types.E_INVARG)
	}
	re, err := cachedPCREPatternWithOptions(pattern, !caseInsensitive, options)
	if err != nil {
		failed := err.(*pcreCompileError)
		return pcreInvalid(fmt.Sprintf("Compile error:  %s (%d)", failed.text(), failed.code))
	}
	if len(replacement) > pcreShortScan && time.Until(deadline) <= 0 {
		return types.Err(types.E_INVARG)
	}

	var parts []pcrsPart
	if trivial || !strings.ContainsAny(replacement, "$\\") {
		parts = []pcrsPart{{text: replacement, group: -1}}
	} else {
		parts, ok = parsePcrsReplacement(replacement, len(re.groups))
		if !ok {
			return pcreInvalid("Compile error:  (pcrs:) Backreference out of range (-304)")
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
			// fallback handles zero-width matches.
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
	}
	return pcreReplacePCRE2(ctx, re, source, parts, global, deadline)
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
	literal := len(parts) == 1 && parts[0].group < 0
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
		var loc []int
		var span [2]int
		switch {
		case literal && re.re2Run != nil:
			// This path is admitted only for ASCII subjects. Each
			// iteration consumes a maximal nonempty run, retaining
			// the loop's deadline and output checks.
			run := re.re2Run
			start := search
			for start < len(source) && !run[source[start]] {
				start++
			}
			if start < len(source) {
				end := start + 1
				for end < len(source) && run[source[end]] {
					end++
				}
				span = [2]int{start - search, end - search}
				loc = span[:]
			}
		case literal:
			loc = re.re2.FindStringIndex(source[search:])
		default:
			loc = re.re2.FindStringSubmatchIndex(source[search:])
		}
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
		if literal {
			out.WriteString(parts[0].text)
		} else {
			writePcrsParts(&out, parts, source, loc, search)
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

func pcreReplacePCRE2(ctx *Execution, re *pcrePattern, source string, parts []pcrsPart, global bool, deadline time.Time) types.Result {
	search := pcreSearch{deadline: deadline}
	var out strings.Builder
	limit := ctx.Session.maxStringConcatFor(ctx.Context)
	last := 0
	for start := 0; start <= len(source); {
		if time.Until(deadline) <= 0 {
			return types.Err(types.E_INVARG)
		}
		loc, rc := search.find(re, source, start)
		if rc == pcre2.PCRE2_ERROR_NOMATCH {
			break
		}
		if rc < 0 {
			return pcreInvalid(fmt.Sprintf("Exec error:  %s (%d)", pcre2.GetErrorMessage(rc), rc))
		}
		if time.Until(deadline) <= 0 {
			return types.Err(types.E_INVARG)
		}
		if out.Cap() == 0 {
			growPcreOutput(&out, len(source), limit)
		}
		out.WriteString(source[last:loc[0]])
		writePcrsParts(&out, parts, source, loc, 0)
		if limit > 0 && out.Len() > limit {
			return ctx.spaceResult()
		}
		last = loc[1]
		if !global || last == start && last == len(source) {
			break
		}
		// pcrs retries an empty match found beyond the search offset.
		// Advance past a character only when the search made no progress.
		if last == start {
			_, width := utf8.DecodeRuneInString(source[start:])
			start += width
		} else {
			start = last
		}
	}
	if last == 0 && out.Len() == 0 {
		return pcreReplaceResult(ctx, source, deadline)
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
// $+ (the highest-numbered group), $` (the subject before the match) and $'
// (the subject after it); any other '$' is a plain character, so "$_", "$$"
// and "${name}" are literal text. A template may hold at most
// PCRS_MAX_SUBMATCHES-1 (32) references. pcrs keeps $` and $' in the slots
// after the last group it has room for, so they also answer for groups 33 and
// 34, and a reference to a higher group is an error.
const (
	pcrsMaxSubmatches = 33
	pcrsBeforeMatch   = pcrsMaxSubmatches
	pcrsAfterMatch    = pcrsMaxSubmatches + 1
)

// writePcrsParts writes the replacement for the match at loc, whose offsets
// count from base in source.
func writePcrsParts(out *strings.Builder, parts []pcrsPart, source string, loc []int, base int) {
	for _, part := range parts {
		out.WriteString(part.text)
		switch part.group {
		case pcrsBeforeMatch:
			out.WriteString(source[:base+loc[0]])
		case pcrsAfterMatch:
			out.WriteString(source[base+loc[1]:])
		default:
			if i := part.group * 2; i >= 0 && i+1 < len(loc) && loc[i] >= 0 {
				out.WriteString(source[base+loc[i] : base+loc[i+1]])
			}
		}
	}
}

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
			if n > captureCount {
				return nil, false
			}
			group, i = n, j
		case next == '&':
			group, i = 0, i+2
		case next == '+':
			group, i = captureCount, i+2
		case next == '`':
			group, i = pcrsBeforeMatch, i+2
		case next == '\'':
			group, i = pcrsAfterMatch, i+2
		default:
			lit.WriteByte('$')
			i++
			continue
		}
		if len(parts) >= pcrsMaxSubmatches-1 || group > pcrsAfterMatch {
			return nil, false
		}
		parts = append(parts, pcrsPart{text: lit.String(), group: group})
		lit.Reset()
	}
	return append(parts, pcrsPart{text: lit.String(), group: -1}), true
}

func isHexDigit(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func parseSedReplaceSpec(spec string) (pattern, replacement, flags string, ok bool) {
	if len(spec) < 4 {
		return "", "", "", false
	}
	delim := spec[1]
	// pcrs discards the first field. Its first byte can itself be
	// the delimiter or quote the delimiter that follows it.
	next := 2
	if spec[0] == delim || spec[0] == '\\' {
		_, next, ok = readDelimited(spec, 0, delim)
		if !ok {
			return "", "", "", false
		}
	}
	pattern, next, ok = readDelimited(spec, next, delim)
	if !ok {
		return "", "", "", false
	}
	replacement, next, ok = readDelimited(spec, next, delim)
	if !ok {
		return "", "", "", false
	}
	// An unquoted fourth delimiter is a syntax error, even though pcrs
	// ignores unknown options.
	for i := next; i < len(spec); i++ {
		if spec[i] == delim {
			return "", "", "", false
		}
		if spec[i] == '\\' {
			i++
		}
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
