package builtins

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/types"
)

// ============================================================================
// LAYER 7.1: STRING BUILTINS
// ============================================================================

// builtinLength returns the length of a string, list, or map
// length(str) -> int
// length(list) -> int
// length(map) -> int
// For strings, returns the raw string length (number of characters), not decoded byte count
func builtinLength(ctx *Execution, args []types.Value) types.Result {
	switch args[0].Type() {
	case types.TYPE_STR:
		// Characters, not bytes; ~XX escapes are not decoded.
		return types.Ok(types.NewInt(int64(args[0].StrCharLen())))
	case types.TYPE_LIST:
		return types.Ok(types.NewInt(int64(args[0].Len())))
	case types.TYPE_MAP:
		return types.Ok(types.NewInt(int64(args[0].Len())))
	default:
		return types.Err(types.E_TYPE)
	}
}

// countDecodedBytes counts the number of bytes in a MOO string,
// treating ~XX sequences as single bytes
// isHexDigit returns true if c is a valid hex digit (0-9, A-F, a-f)
// builtinStrsub replaces all occurrences of old with new in subject
// strsub(subject, old, new [, case_matters]) -> str
func builtinStrsub(ctx *Execution, args []types.Value) types.Result {
	subj := args[0].Str()
	oldStr := args[1].Str()
	newStr := args[2].Str()

	// Empty old string is invalid
	if oldStr == "" {
		return types.Err(types.E_INVARG)
	}

	caseSensitive := false
	if len(args) == 4 {
		caseSensitive = args[3].Truthy()
	}

	// The limit is read (from the load_server_options cache) before the result
	// is built, so a result over it is refused without being allocated: the
	// result's size is count(old) * len(new), which a caller can make quadratic
	// in its inputs. Toast's bf_strsub stops the same way, at its stream limit.
	ctx.Session.UpdateContextLimits(ctx.Context)

	var result string
	var errCode types.ErrorCode
	if caseSensitive {
		result, errCode = replaceAllWithin(ctx, subj, oldStr, newStr)
	} else {
		result, errCode = replaceAllCaseInsensitive(ctx, subj, oldStr, newStr)
	}
	if errCode == types.E_QUOTA {
		return ctx.spaceResult()
	}
	if errCode != types.E_NONE {
		return types.Err(errCode)
	}

	return types.Ok(types.NewStr(result))
}

// replaceAllWithin is strings.ReplaceAll for a non-empty old, except that it
// returns ctx.CheckStringLimit's error, having allocated nothing, when the
// result would be over the string limit. It counts the matches once and then
// builds, the same work strings.ReplaceAll does.
func replaceAllWithin(ctx *Execution, s, old, new string) (string, types.ErrorCode) {
	matches := strings.Count(s, old)
	size := len(s) + matches*(len(new)-len(old))
	if errCode := ctx.CheckStringLimit(size); errCode != types.E_NONE {
		return "", errCode
	}
	if matches == 0 {
		return s, types.E_NONE
	}

	var result strings.Builder
	result.Grow(size)
	start := 0
	for range matches {
		match := start + strings.Index(s[start:], old)
		result.WriteString(s[start:match])
		result.WriteString(new)
		start = match + len(old)
	}
	result.WriteString(s[start:])
	return result.String(), types.E_NONE
}

// builtinIndex finds the first occurrence of needle in haystack
// index(haystack, needle [, case_matters [, start]]) -> int
func builtinIndex(ctx *Execution, args []types.Value) types.Result {
	caseSensitive := false
	if len(args) >= 3 {
		caseSensitive = args[2].Truthy()
	}

	// The 4th argument is an offset that:
	// 1. Shifts the start position (search from offset+1)
	// 2. Adjusts the returned position (result - offset)
	offset := 0
	if len(args) == 4 {
		if args[3].Type() != types.TYPE_INT {
			return types.Err(types.E_TYPE)
		}
		// Toast reads the offset into a C int, keeping the low 32 bits.
		offset = int(int32(args[3].Int()))
		// Negative offset is invalid
		if offset < 0 {
			return types.Err(types.E_INVARG)
		}
	}

	// Positions count characters; see types.CharView.
	hv := types.NewCharView(args[0])
	nv := types.NewCharView(args[1])

	// Start searching from position (offset + 1) in 1-based terms
	// which is offset in 0-based terms
	startIdx := offset

	if nv.Len() == 0 && startIdx <= hv.Len() {
		return types.Ok(types.NewInt(1))
	}

	if startIdx >= hv.Len() {
		return types.Ok(types.NewInt(0))
	}

	// Search
	for i := startIdx; i <= hv.Len()-nv.Len(); i++ {
		match := true
		for j := 0; j < nv.Len(); j++ {
			if !types.CharEqual(hv.At(i+j), nv.At(j), !caseSensitive) {
				match = false
				break
			}
		}
		if match {
			// Return position adjusted by offset
			// i is 0-based, so actual position is i+1
			// Result is (i+1) - offset
			result := int64(i + 1 - offset)
			if result <= 0 {
				return types.Ok(types.NewInt(0))
			}
			return types.Ok(types.NewInt(result))
		}
	}

	return types.Ok(types.NewInt(0))
}

// builtinRindex finds the last occurrence of needle in haystack
// rindex(haystack, needle [, case_matters [, offset]]) -> int
// offset is 0 or negative; specifies end position for search (from end of string)
func builtinRindex(ctx *Execution, args []types.Value) types.Result {
	caseSensitive := false
	if len(args) >= 3 {
		caseSensitive = args[2].Truthy()
	}

	hv := types.NewCharView(args[0])
	nv := types.NewCharView(args[1])

	// Handle offset (4th argument)
	// offset <= 0: specifies search end position (length + offset)
	// offset > 0: invalid
	endPos := hv.Len() // Default: search whole string
	if len(args) == 4 {
		if args[3].Type() != types.TYPE_INT {
			return types.Err(types.E_TYPE)
		}
		// Toast reads the offset into a C int, keeping the low 32 bits.
		offset := int(int32(args[3].Int()))
		if offset > 0 {
			return types.Err(types.E_INVARG)
		}
		// offset is 0 or negative
		endPos = hv.Len() + offset
		if endPos < 0 {
			return types.Ok(types.NewInt(0))
		}
	}
	if endPos < nv.Len() {
		return types.Ok(types.NewInt(0))
	}

	// Search backwards from endPos
	startSearch := endPos - nv.Len()
	if startSearch < 0 {
		startSearch = 0
	}
	if startSearch > hv.Len()-nv.Len() {
		startSearch = hv.Len() - nv.Len()
	}

	for i := startSearch; i >= 0; i-- {
		match := true
		for j := 0; j < nv.Len(); j++ {
			if !types.CharEqual(hv.At(i+j), nv.At(j), !caseSensitive) {
				match = false
				break
			}
		}
		if match {
			return types.Ok(types.NewInt(int64(i + 1))) // 1-based
		}
	}

	return types.Ok(types.NewInt(0))
}

// builtinStrcmp compares two strings lexicographically (case-sensitive)
// strcmp(str1, str2) -> int (negative, zero, or positive)
func builtinStrcmp(ctx *Execution, args []types.Value) types.Result {
	cmp := strings.Compare(args[0].Str(), args[1].Str())
	return types.Ok(types.NewInt(int64(cmp)))
}

// builtinUpcase converts string to uppercase
// upcase(str) -> str
func builtinUpcase(ctx *Execution, args []types.Value) types.Result {
	return types.Ok(types.NewStr(strings.ToUpper(args[0].Str())))
}

// builtinDowncase converts string to lowercase
// downcase(str) -> str
func builtinDowncase(ctx *Execution, args []types.Value) types.Result {
	return types.Ok(types.NewStr(strings.ToLower(args[0].Str())))
}

// builtinCapitalize uppercases only the first character of the string,
// leaving the rest unchanged. This matches the MOO library verb
// $string_utils:capitalize ("string with first letter capitalized").
// capitalize is not a ToastStunt C++ builtin; it is Barn-only.
// capitalize(str) -> str
func builtinCapitalize(ctx *Execution, args []types.Value) types.Result {
	s := args[0].Str()
	if s == "" {
		return types.Ok(types.NewStr(""))
	}
	// Uppercase only the first character (byte-indexed, matching MOO's
	// string[1] semantics), leaving the remainder of the string intact.
	return types.Ok(types.NewStr(strings.ToUpper(s[:1]) + s[1:]))
}

// builtinExplode splits a string into a list of substrings
// explode(str [, delimiter [, adjacent]]) -> list
func builtinExplode(ctx *Execution, args []types.Value) types.Result {
	s := args[0].Str()

	delim := " "
	if len(args) >= 2 {
		if args[1].Type() != types.TYPE_STR {
			return types.Err(types.E_TYPE)
		}
		if args[1].Str() != "" {
			delim = string([]byte{args[1].Str()[0]})
		}
	}

	adjacent := false
	if len(args) == 3 {
		adjacent = args[2].Truthy()
	}

	limit := ctx.Session.ListValueLimitForTask(ctx.Context)
	remaining := limit - types.ListBytes(nil)
	if limit > 0 && remaining < 0 {
		return ctx.spaceResult()
	}

	// Count and size only the pieces that will appear in the result.
	emptyStringBytes := types.ValueBytes(types.NewStr(""))
	count := 0
	for part := range strings.SplitSeq(s, delim) {
		if !adjacent && part == "" {
			continue
		}
		if limit > 0 {
			if remaining < emptyStringBytes || len(part) > remaining-emptyStringBytes {
				return ctx.spaceResult()
			}
			remaining -= emptyStringBytes + len(part)
		}
		count++
	}

	values := make([]types.Value, 0, count)
	for part := range strings.SplitSeq(s, delim) {
		if adjacent || part != "" {
			values = append(values, types.NewStr(part))
		}
	}

	return types.Ok(types.NewList(values))
}

// builtinImplode joins a list of strings into a single string
// implode(list [, delimiter]) -> str
func builtinImplode(ctx *Execution, args []types.Value) types.Result {
	list := args[0]

	delimiter := ""
	if len(args) == 2 {
		if args[1].Type() != types.TYPE_STR {
			return types.Err(types.E_TYPE)
		}
		delimiter = args[1].Str()
	}

	// Convert list elements to strings
	parts := make([]string, list.Len())
	for i := 1; i <= list.Len(); i++ {
		elem := list.Get(i)
		if elem.Type() != types.TYPE_STR {
			return types.Err(types.E_TYPE)
		}
		parts[i-1] = elem.Str()
	}

	result := strings.Join(parts, delimiter)

	// Check string limit
	if err := ctx.Session.CheckStringLimitForTask(ctx.Context, result); err != types.E_NONE {
		return types.Err(err)
	}

	return types.Ok(types.NewStr(result))
}

// builtinTrim removes leading and trailing characters
// trim(str [, chars]) -> str
func builtinTrim(ctx *Execution, args []types.Value) types.Result {
	s := args[0].Str()
	if len(args) == 1 {
		// Trim whitespace
		return types.Ok(types.NewStr(strings.TrimSpace(s)))
	}

	// Trim specific characters
	if args[1].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	return types.Ok(types.NewStr(strings.Trim(s, args[1].Str())))
}

// builtinLtrim removes leading characters
// ltrim(str [, chars]) -> str
func builtinLtrim(ctx *Execution, args []types.Value) types.Result {
	s := args[0].Str()
	if len(args) == 1 {
		// Trim whitespace
		return types.Ok(types.NewStr(strings.TrimLeftFunc(s, unicode.IsSpace)))
	}

	// Trim specific characters
	if args[1].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	return types.Ok(types.NewStr(strings.TrimLeft(s, args[1].Str())))
}

// builtinRtrim removes trailing characters
// rtrim(str [, chars]) -> str
func builtinRtrim(ctx *Execution, args []types.Value) types.Result {
	s := args[0].Str()
	if len(args) == 1 {
		// Trim whitespace
		return types.Ok(types.NewStr(strings.TrimRightFunc(s, unicode.IsSpace)))
	}

	// Trim specific characters
	if args[1].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	return types.Ok(types.NewStr(strings.TrimRight(s, args[1].Str())))
}

// ============================================================================
// HELPER FUNCTIONS
// ============================================================================

// builtinStrtr translates characters in a string
// strtr(str, from, to [, case_matters]) -> str
func builtinStrtr(ctx *Execution, args []types.Value) types.Result {
	caseSensitive := false
	if len(args) == 4 {
		caseSensitive = args[3].Truthy()
	}

	sv := types.NewCharView(args[0])
	fromChars := types.SplitChars(args[1].Str())
	toChars := types.SplitChars(args[2].Str())

	// Empty from string - return unchanged
	if len(fromChars) == 0 {
		return types.Ok(args[0])
	}

	// Build translation map
	// If to is shorter than from, extra chars in from are DELETED
	// If to is longer than from, ignore extra chars in to
	// If duplicate chars in from, LAST occurrence wins
	var result strings.Builder
	result.Grow(len(args[0].Str()))
	for i := 0; i < sv.Len(); i++ {
		ch := sv.At(i)
		// Find the LAST matching character in from (duplicates: last wins)
		matchIdx := -1
		for k, fc := range fromChars {
			if types.CharEqual(ch, fc, !caseSensitive) {
				matchIdx = k
			}
		}

		if matchIdx < 0 {
			result.WriteString(ch)
			continue
		}
		// If matchIdx >= len(toChars), the character is deleted
		if matchIdx < len(toChars) {
			replacement := toChars[matchIdx]
			if !caseSensitive {
				replacement = matchCharCase(ch, replacement)
			}
			result.WriteString(replacement)
		}
	}

	return types.Ok(types.NewStr(result.String()))
}

// matchCharCase gives replacement the case of original when both are valid
// code points (strtr's case-insensitive mode preserves the source case).
func matchCharCase(original, replacement string) string {
	r, size := utf8.DecodeRuneInString(original)
	rr, rsize := utf8.DecodeRuneInString(replacement)
	if (r == utf8.RuneError && size <= 1) || (rr == utf8.RuneError && rsize <= 1) {
		return replacement
	}
	if unicode.IsUpper(r) {
		return string(unicode.ToUpper(rr))
	}
	if unicode.IsLower(r) {
		return string(unicode.ToLower(rr))
	}
	return replacement
}

// replaceAllCaseInsensitive performs case-insensitive string replacement,
// matching character by character and copying unmatched characters' raw bytes.
// It returns ctx.CheckStringLimit's error when the result would be over the
// string limit, and stops building at the replacement that would pass it.
func replaceAllCaseInsensitive(ctx *Execution, s, old, new string) (string, types.ErrorCode) {
	sv := types.CharViewOf(s)
	ov := types.CharViewOf(old)
	if ov.Len() == 0 {
		return s, ctx.CheckStringLimit(len(s))
	}

	var result strings.Builder
	result.Grow(len(s))
	i := 0
	for i < sv.Len() {
		if i+ov.Len() <= sv.Len() {
			match := true
			for j := 0; j < ov.Len(); j++ {
				if !types.CharEqual(sv.At(i+j), ov.At(j), true) {
					match = false
					break
				}
			}
			if match {
				if errCode := ctx.CheckStringLimit(result.Len() + len(new)); errCode != types.E_NONE {
					return "", errCode
				}
				result.WriteString(new)
				i += ov.Len()
				continue
			}
		}
		result.WriteString(sv.At(i))
		i++
	}

	// Unmatched characters are not checked as they are copied: they add at
	// most len(s) bytes.
	if errCode := ctx.CheckStringLimit(result.Len()); errCode != types.E_NONE {
		return "", errCode
	}
	return result.String(), types.E_NONE
}

// ============================================================================
// LAYER 8.1: REGEX BUILTINS
// ============================================================================

// builtinMatch implements match(subject, pattern [, case_matters]) -> list
// MOO-style regex matching. Returns {start, end, subs, subject} or {} if no match.
func builtinMatch(ctx *Execution, args []types.Value) types.Result {
	subject := args[0].Str()

	if args[1].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	pattern := args[1].Str()

	// Case-insensitive by default; truthy third argument enables case-sensitive matching.
	caseSensitive := false
	if len(args) > 2 {
		caseSensitive = args[2].Truthy()
	}

	re, err := cachedMOOPattern(pattern, caseSensitive, false)
	if err != nil {
		return types.Err(types.E_INVARG)
	}

	loc, err := re.find(subject)
	if err != nil {
		return types.Err(types.E_QUOTA)
	}
	if loc == nil {
		// No match - return empty list
		return types.Ok(types.NewList([]types.Value{}))
	}

	return types.Ok(buildMatchResult(subject, loc))
}

// builtinRmatch implements rmatch(subject, pattern [, case_matters]) -> list
// Like match but finds the last occurrence.
func builtinRmatch(ctx *Execution, args []types.Value) types.Result {
	subject := args[0].Str()

	if args[1].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	pattern := args[1].Str()

	// Case-insensitive by default; truthy third argument enables case-sensitive matching.
	caseSensitive := false
	if len(args) > 2 {
		caseSensitive = args[2].Truthy()
	}

	re, requiresSuffixScan, err := cachedMOORightmostPattern(pattern, caseSensitive)
	if err != nil {
		return types.Err(types.E_INVARG)
	}
	if !requiresSuffixScan && re.extended == nil && !isASCII(subject) {
		// Non-ASCII subjects use the suffix scan, stepping by character.
		re, err = cachedMOOPattern(pattern, caseSensitive, true)
		if err != nil {
			return types.Err(types.E_INVARG)
		}
		requiresSuffixScan = true
	}

	if requiresSuffixScan {
		cv := types.CharViewOf(subject)
		for k := cv.Len(); k >= 0; k-- {
			i := cv.ByteOffset(k)
			loc := re.FindStringSubmatchIndex(subject[i:])
			if loc == nil {
				continue
			}
			for j, idx := range loc {
				if idx >= 0 {
					loc[j] += i
				}
			}
			return types.Ok(buildMatchResult(subject, loc))
		}
		return types.Ok(types.NewList([]types.Value{}))
	}

	loc, err := re.find(subject)
	if err != nil {
		return types.Err(types.E_QUOTA)
	}
	if loc == nil {
		return types.Ok(types.NewList([]types.Value{}))
	}
	if re.extended != nil {
		return types.Ok(buildMatchResult(subject, loc))
	}
	// Drop the greedy-prefix match and promote its wrapper capture to the full
	// match. The remaining captures are the original MOO pattern's captures.
	loc[0], loc[1] = loc[2], loc[3]
	copy(loc[2:], loc[4:])
	loc = loc[:len(loc)-2]

	return types.Ok(buildMatchResult(subject, loc))
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// builtinSubstitute implements substitute(template, match_result) -> str
// Substitutes captured groups from match result into template.
// Template syntax: %1, %2, etc. for captured groups, %% for literal %
func builtinSubstitute(ctx *Execution, args []types.Value) types.Result {
	template := args[0].Str()

	if args[1].Type() != types.TYPE_LIST {
		return types.Err(types.E_TYPE)
	}
	matchResult := args[1]

	// subs must be a well-formed match() result: exactly {start, end, groups, subject}
	// where groups is a list of exactly nine {start, end} marker pairs and EVERY index
	// lies within subject. ToastStunt validates the whole structure eagerly and raises
	// E_INVARG for malformed match data rather than best-effort substituting -- so an
	// out-of-range marker is rejected even when the template never references it.
	if matchResult.Len() != 4 {
		return types.Err(types.E_INVARG)
	}

	if matchResult.Get(1).Type() != types.TYPE_INT {
		return types.Err(types.E_INVARG)
	}
	startVal := matchResult.Get(1).Int()
	if matchResult.Get(2).Type() != types.TYPE_INT {
		return types.Err(types.E_INVARG)
	}
	endVal := matchResult.Get(2).Int()

	subs := matchResult.Get(3)
	if subs.Type() != types.TYPE_LIST || subs.Len() != 9 {
		return types.Err(types.E_INVARG)
	}

	if matchResult.Get(4).Type() != types.TYPE_STR {
		return types.Err(types.E_INVARG)
	}
	subjectText := matchResult.Get(4).Str()
	subjectView := types.CharViewOf(subjectText)
	subjectLen := subjectView.Len()
	validRange := func(start, end int, allowUnused bool) bool {
		if allowUnused && start == 0 && end == -1 {
			return true
		}
		return start >= 1 && start <= subjectLen+1 && end >= 0 && end <= subjectLen && start-1 <= end
	}

	if !validRange(int(startVal), int(endVal), false) {
		return types.Err(types.E_INVARG)
	}
	if subs.Len() != 9 {
		return types.Err(types.E_INVARG)
	}

	groupRanges := make([][2]int, 9)
	for i := 1; i <= 9; i++ {
		groupRange := subs.Get(i)
		if groupRange.Type() != types.TYPE_LIST || groupRange.Len() != 2 {
			return types.Err(types.E_INVARG)
		}
		if groupRange.Get(1).Type() != types.TYPE_INT {
			return types.Err(types.E_INVARG)
		}
		if groupRange.Get(2).Type() != types.TYPE_INT {
			return types.Err(types.E_INVARG)
		}
		start := int(groupRange.Get(1).Int())
		end := int(groupRange.Get(2).Int())
		if !validRange(start, end, true) {
			return types.Err(types.E_INVARG)
		}
		groupRanges[i-1] = [2]int{start, end}
	}

	extract := func(start, end int) string {
		if start == 0 && end == -1 {
			return ""
		}
		return subjectView.Slice(start-1, end)
	}

	// Process template and substitute %N with captured groups.
	var result strings.Builder
	limit := ctx.Session.maxStringConcatFor(ctx.Context)
	for i := 0; i < len(template); i++ {
		piece := template[i : i+1]
		if template[i] == '%' {
			i++
			if i == len(template) {
				return types.Err(types.E_INVARG)
			}
			switch escape := template[i]; {
			case escape == '%':
				piece = "%"
			case escape == '0':
				piece = extract(int(startVal), int(endVal))
			case escape >= '1' && escape <= '9':
				groupRange := groupRanges[escape-'1']
				piece = extract(groupRange[0], groupRange[1])
			default:
				return types.Err(types.E_INVARG)
			}
		}
		if limit > 0 && len(piece) > limit-result.Len() {
			return ctx.spaceResult()
		}
		result.WriteString(piece)
	}

	return types.Ok(types.NewStr(result.String()))
}

// buildMatchResult converts regexp byte offsets into MOO's 1-based character
// positions. Go's regexp matches only at rune boundaries and treats an invalid
// byte as a one-byte rune, so every offset starts a character.
func buildMatchResult(subject string, loc []int) types.Value {
	cv := types.CharViewOf(subject)
	start := types.NewInt(int64(cv.CharIndexOfByte(loc[0]) + 1))
	end := types.NewInt(int64(cv.CharIndexOfByte(loc[1])))
	subs := make([]types.Value, 9)
	for i := 0; i < 9; i++ {
		subStart := int64(0)
		subEnd := int64(-1)
		subIdx := i + 1
		if subIdx*2+1 < len(loc) && loc[subIdx*2] >= 0 {
			subStart = int64(cv.CharIndexOfByte(loc[subIdx*2]) + 1)
			subEnd = int64(cv.CharIndexOfByte(loc[subIdx*2+1]))
		}
		subs[i] = types.NewList([]types.Value{types.NewInt(subStart), types.NewInt(subEnd)})
	}
	return types.NewList([]types.Value{
		start,
		end,
		types.NewList(subs),
		types.NewStr(subject),
	})
}

// errMOOPatternMisplacedEOL reports a '$' that Toast's regex compiler rejects.
var errMOOPatternMisplacedEOL = errors.New("misplaced $ in MOO pattern")

// regexp2 gives \b and \B Unicode semantics even in its RE2 mode. Keep the
// existing ASCII boundary behavior when a pattern moves to the extended engine.
var mooBoundaryEscape = regexp.MustCompile(`\\(?:\\|[bB])`)

func extendMOORegexpBoundaries(pattern string) string {
	const boundary = "(?-i:(?:(?<![a-zA-Z0-9_])(?=[a-zA-Z0-9_])|(?<=[a-zA-Z0-9_])(?![a-zA-Z0-9_])))"
	return mooBoundaryEscape.ReplaceAllStringFunc(pattern, func(escape string) string {
		switch escape {
		case "\\b":
			return boundary
		case "\\B":
			return "(?!" + boundary + ")"
		default:
			return escape
		}
	})
}

// translateMOOPattern returns a pattern for RE2, or for the extended engine
// when it needs directional assertions or numbered backreferences.
func translateMOOPattern(pattern string) (string, bool, error) {
	var result strings.Builder
	extended := false
	beginning := true // start of pattern, group, or alternative
	captures, maxReference := 0, 0
	i := 0
	inClass := false // inside [...] — MOO gives '%' no special meaning there
	classStart := -1 // index of the first member position (after '[' or '[^')
	for i < len(pattern) {
		if inClass {
			c := pattern[i]
			switch {
			case c == ']' && i == classStart:
				// ']' immediately after '[' or '[^' is a literal member.
				result.WriteString("\\]")
			case c == ']':
				inClass = false
				result.WriteByte(']')
			case c == '\\':
				// Literal backslash member; Go would read it as an escape.
				result.WriteString("\\\\")
			default:
				// Everything else — including '%' — is a literal or has
				// identical class semantics ('^' '-') in MOO and Go.
				result.WriteByte(c)
			}
			i++
			continue
		}
		if pattern[i] == '%' && i+1 == len(pattern) {
			// A trailing escape has nothing to quote; Toast's regex compiler
			// rejects it and match()/rmatch() raise E_INVARG.
			return "", false, errors.New("trailing % in pattern")
		}
		if pattern[i] == '%' {
			// MOO regex (ToastStunt's Spencer "rx") uses '%' as the escape
			// character. Only a small set of '% + char' sequences are special;
			// EVERY other one is the literal following character. In particular
			// there are NO Perl-style %d/%s classes: "%d" matches a literal 'd'.
			c := pattern[i+1]
			switch c {
			case 'w': // word constituent
				result.WriteString("[a-zA-Z0-9_]")
			case 'W': // non-word constituent
				result.WriteString("[^a-zA-Z0-9_]")
			case 'b': // word boundary
				result.WriteString("\\b")
			case 'B': // not a word boundary
				result.WriteString("\\B")
			case '<': // beginning of a word
				extended = true
				result.WriteString("(?-i:(?<![a-zA-Z0-9])(?=[a-zA-Z0-9]))")
			case '>': // end of a word
				extended = true
				result.WriteString("(?-i:(?<=[a-zA-Z0-9])(?![a-zA-Z0-9]))")
			case '(': // start capture group
				captures++
				result.WriteByte('(')
			case ')': // end capture group
				result.WriteByte(')')
			case '|': // alternation
				result.WriteByte('|')
			case '1', '2', '3', '4', '5', '6', '7', '8', '9':
				extended = true
				maxReference = max(maxReference, int(c-'0'))
				result.WriteString("\\k<")
				result.WriteByte(c)
				result.WriteByte('>')
			default:
				// Any other escaped char is that literal character.
				result.WriteString(regexp.QuoteMeta(string(c)))
			}
			beginning = c == '(' || c == '|'
			i += 2
		} else {
			// Regular character - escape if special in Go regex
			// EXCEPT chars that have the same meaning in MOO and Go regex:
			// ^ $ [ ] are passed through (anchors and character classes)
			// . + * ? also pass through (they work the same in MOO and Go)
			c := pattern[i]
			if c == '^' && !beginning {
				return "", false, errors.New("misplaced ^ in MOO pattern")
			}
			if c == '[' {
				inClass = true
				classStart = i + 1
				if i+1 < len(pattern) && pattern[i+1] == '^' {
					classStart = i + 2
				}
			}
			if c == '$' {
				// Toast's regexpr.c (Reol, under RE_CONTEXT_INDEP_OPS) accepts
				// '$' only at the end of the pattern or before "%|" or "%)";
				// anywhere else it is an invalid pattern (E_INVARG).
				rest := pattern[i+1:]
				if rest != "" && !strings.HasPrefix(rest, "%|") && !strings.HasPrefix(rest, "%)") {
					return "", false, errMOOPatternMisplacedEOL
				}
			}
			if strings.ContainsRune("{}()|\\", rune(c)) {
				result.WriteByte('\\')
			}
			result.WriteByte(c)
			beginning = false
			i++
		}
	}
	translated := result.String()
	if extended {
		translated = extendMOORegexpBoundaries(translated)
	}
	if maxReference > captures {
		// Toast compiles references to undefined registers successfully.
		// Define them in an unreachable branch so the engine does likewise
		// and attempts to match those registers fail at execution time.
		translated = "(?:" + translated + ")(?:(?!)" + strings.Repeat("()", maxReference-captures) + ")?"
	}
	return translated, extended, nil
}

func stringsDescriptors() []Descriptor {
	return []Descriptor{
		function("length", builtinLength, 1, 1, -1),
		function("strsub", builtinStrsub, 3, 4, 2, 2, 2, -1),
		function("strtr", builtinStrtr, 3, 4, 2, 2, 2, -1),
		function("index", builtinIndex, 2, 4, 2, 2, -1, 0),
		function("rindex", builtinRindex, 2, 4, 2, 2, -1, 0),
		function("strcmp", builtinStrcmp, 2, 2, 2, 2),
		function("upcase", builtinUpcase, 1, 1, 2).plainArityError().hidden().withCapability(config.BarnExtensions),
		function("downcase", builtinDowncase, 1, 1, 2).plainArityError().hidden().withCapability(config.BarnExtensions),
		function("capitalize", builtinCapitalize, 1, 1, 2).plainArityError().hidden().withCapability(config.BarnExtensions),
		function("explode", builtinExplode, 1, 3, 2, 2, argFlag),
		function("implode", builtinImplode, 1, 2, 4, 2).plainArityError().hidden().withCapability(config.BarnExtensions),
		function("trim", builtinTrim, 1, 2, 2, 2).plainArityError().hidden().withCapability(config.BarnExtensions),
		function("ltrim", builtinLtrim, 1, 2, 2, 2).plainArityError().hidden().withCapability(config.BarnExtensions),
		function("rtrim", builtinRtrim, 1, 2, 2, 2).plainArityError().hidden().withCapability(config.BarnExtensions),
		function("match", builtinMatch, 2, 3, 2, 2, -1),
		function("rmatch", builtinRmatch, 2, 3, 2, 2, -1),
		function("substitute", builtinSubstitute, 2, 2, 2, 4),
	}
}
