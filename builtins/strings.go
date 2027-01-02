package builtins

import (
	"encoding/binary"
	"errors"
	"math"
	"math/bits"
	"regexp"
	"slices"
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
	if value, ok := lengthValue(args[0]); ok {
		return types.Ok(value)
	}
	return types.Err(types.E_TYPE)
}

func lengthValue(value types.Value) (types.Value, bool) {
	switch value.Type() {
	case types.TYPE_STR:
		// Characters, not bytes; ~XX escapes are not decoded.
		return types.NewInt(int64(value.StrCharLen())), true
	case types.TYPE_LIST, types.TYPE_MAP:
		return types.NewInt(int64(value.Len())), true
	default:
		return types.None, false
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
		singleByte := args[0].StrIsSingleByte() && args[1].StrIsSingleByte()
		result, errCode = replaceAllCaseInsensitive(ctx, subj, oldStr, newStr, singleByte)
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

	return types.Ok(types.NewInt(StringIndex(args[0], args[1], caseSensitive, offset)))
}

// StringIndex returns the 1-based character position relative to a nonnegative
// character offset, or zero if the needle is absent. Both values must be strings.
func StringIndex(haystackValue, needleValue types.Value, caseSensitive bool, offset int) int64 {
	haystack, needle := haystackValue.Str(), needleValue.Str()
	// Go string equality checks length and shared storage before comparing
	// bytes. An exact match at the origin needs neither folding nor decoding.
	if offset == 0 && haystack == needle {
		return 1
	}
	hayLen, needleLen := haystackValue.StrCharLen(), needleValue.StrCharLen()

	// Start searching from position (offset + 1) in 1-based terms
	// which is offset in 0-based terms
	startIdx := offset

	if needleLen == 0 && startIdx <= hayLen {
		return 1
	}

	if startIdx >= hayLen {
		return 0
	}

	// i is the 0-based character index of the first match at or after
	// startIdx, or -1.
	i := -1
	if hayLen == len(haystack) && needleLen == len(needle) {
		// Every character is one byte, so character indexes are byte offsets.
		var found int
		if caseSensitive {
			found = strings.Index(haystack[startIdx:], needle)
		} else {
			found = indexFoldSingleByte(haystack[startIdx:], needle)
		}
		if found >= 0 {
			i = startIdx + found
		}
	} else {
		i = searchChars(haystack, needle, !caseSensitive, startIdx, types.CharByteOffset(haystack, startIdx), hayLen-needleLen)
	}
	if i < 0 {
		return 0
	}
	// i is 0-based and at least offset, so the position i+1-offset is >= 1.
	return int64(i + 1 - offset)
}

// charSize returns the byte length of the character starting at s[p].
func charSize(s string, p int) int {
	if s[p] < utf8.RuneSelf {
		return 1
	}
	_, size := utf8.DecodeRuneInString(s[p:])
	return size
}

// equalFoldSingleByte compares two equal-length strings whose characters are
// all one byte, as types.CharEqual with fold does per character: ASCII letters
// fold, and every other byte (an invalid high byte included) only equals itself.
func equalFoldSingleByte[S ~string | ~[]byte](a, b S) bool {
	for i := 0; i < len(a); i++ {
		if a[i] != b[i] && asciiLower(a[i]) != asciiLower(b[i]) {
			return false
		}
	}
	return true
}

// indexFoldSingleByte is strings.Index under equalFoldSingleByte's folding;
// both strings hold only one-byte characters and needle is non-empty.
func indexFoldSingleByte[S ~string | ~[]byte](haystack, needle S) int {
	first := asciiLower(needle[0])
	starts := len(haystack) - len(needle) + 1
	i := 0
	if starts >= 8 {
		lastOffset := len(needle) - 1
		firstByte := newFoldedSearchByte(first)
		lastByte := newFoldedSearchByte(asciiLower(needle[lastOffset]))
		for ; starts-i >= 8; i += 8 {
			for matches := matchingEnds(haystack[i:], lastOffset, firstByte, lastByte); matches != 0; matches &= matches - 1 {
				pos := i + bits.TrailingZeros64(matches)/8
				if equalFoldSingleByte(haystack[pos+1:pos+len(needle)], needle[1:]) {
					return pos
				}
			}
		}
	}
	for ; i < starts; i++ {
		if asciiLower(haystack[i]) == first && equalFoldSingleByte(haystack[i+1:i+len(needle)], needle[1:]) {
			return i
		}
	}
	return -1
}

// lastIndexFoldSingleByte is strings.LastIndex under equalFoldSingleByte's
// folding; both strings hold only one-byte characters and needle is non-empty.
func lastIndexFoldSingleByte(haystack, needle string) int {
	first := asciiLower(needle[0])
	i := len(haystack) - len(needle)
	if i >= 7 {
		lastOffset := len(needle) - 1
		firstByte := newFoldedSearchByte(first)
		lastByte := newFoldedSearchByte(asciiLower(needle[lastOffset]))
		for ; i >= 7; i -= 8 {
			start := i - 7
			for matches := matchingEnds(haystack[start:], lastOffset, firstByte, lastByte); matches != 0; {
				bit := 63 - bits.LeadingZeros64(matches)
				pos := start + bit/8
				if equalFoldSingleByte(haystack[pos+1:pos+len(needle)], needle[1:]) {
					return pos
				}
				matches &^= uint64(1) << bit
			}
		}
	}
	for ; i >= 0; i-- {
		if asciiLower(haystack[i]) == first && equalFoldSingleByte(haystack[i+1:i+len(needle)], needle[1:]) {
			return i
		}
	}
	return -1
}

type foldedSearchByte struct {
	foldMask uint64
	repeated uint64
}

func newFoldedSearchByte(lower byte) foldedSearchByte {
	var foldMask uint64
	// Setting bit 5 matches exactly the two cases of an ASCII letter.
	if lower >= 'a' && lower <= 'z' {
		foldMask = 0x2020202020202020
	}
	return foldedSearchByte{foldMask: foldMask, repeated: uint64(lower) * 0x0101010101010101}
}

// matchingEnds sets one high bit per candidate start where both ends of the
// needle match. The caller has checked that all eight candidates fit.
func matchingEnds[S ~string | ~[]byte](s S, lastOffset int, first, last foldedSearchByte) uint64 {
	const lowBits = 0x7f7f7f7f7f7f7f7f
	const highBits = 0x8080808080808080
	starts := binary.LittleEndian.Uint64([]byte(s))
	ends := binary.LittleEndian.Uint64([]byte(s[lastOffset:]))
	diff := ((starts | first.foldMask) ^ first.repeated) | ((ends | last.foldMask) ^ last.repeated)
	// Adding 0x7f sets the high bit for a nonzero low seven bits.
	// Masking before addition prevents any carry into another byte.
	return ^(((diff & lowBits) + lowBits) | diff) & highBits
}

// searchChars tests each character start of haystack from character index
// from (at byte offset fromByte) through character index last for a match of
// the non-empty needle under charPrefixLen. It returns the first matching
// index, or -1. A character can only match needle's first character if its
// first byte is the same byte, or with
// fold the same ASCII letter in either case, or either side is multibyte (a
// multibyte character can fold to ASCII: U+212A KELVIN SIGN lowercases to
// "k"), so other starts are skipped without comparing.
func searchChars(haystack, needle string, fold bool, from, fromByte, last int) int {
	n0 := needle[0]
	lo, up := n0, n0
	if fold {
		lo, up = asciiLower(n0), asciiUpper(n0)
	}
	anyASCIIMayMatch := fold && n0 >= utf8.RuneSelf
	p := fromByte
	for ci := from; ci <= last; ci++ {
		b := haystack[p]
		candidate := b == n0
		if fold {
			candidate = foldedCharPrefixCandidate(b, lo, up, anyASCIIMayMatch)
		}
		if candidate && charPrefixLen(haystack[p:], needle, fold) >= 0 {
			return ci
		}
		p += charSize(haystack, p)
	}
	return -1
}

// A non-ASCII code point on either side may fold to ASCII.
func foldedCharPrefixCandidate(b, lo, up byte, anyASCIIMayMatch bool) bool {
	return b == lo || b == up || b >= utf8.RuneSelf || anyASCIIMayMatch
}

// charStartBefore returns the last character's byte offset in a nonempty
// prefix ending on a character boundary. Malformed UTF-8 advances by one byte.
func charStartBefore(s string, end int) int {
	if s[end-1] < utf8.RuneSelf {
		return end - 1
	}
	_, size := utf8.DecodeLastRuneInString(s[:end])
	return end - size
}

// lastSearchChars checks character starts backwards so a match near the end
// does not require comparing the needle against all earlier prefixes.
func lastSearchChars(haystack, needle string, fold bool, hayLen, last int) int {
	end := last + 1
	p := len(haystack)
	if end <= hayLen-end {
		p = types.CharByteOffset(haystack, end)
	} else {
		for ci := hayLen; ci > end; ci-- {
			p = charStartBefore(haystack, p)
		}
	}
	n0 := needle[0]
	lo, up := n0, n0
	if fold {
		lo, up = asciiLower(n0), asciiUpper(n0)
	}
	anyASCIIMayMatch := fold && n0 >= utf8.RuneSelf
	for ci := last; ci >= 0; ci-- {
		p--
		b := haystack[p]
		var candidate bool
		if b < utf8.RuneSelf {
			candidate = b == lo || b == up || anyASCIIMayMatch
		} else {
			_, size := utf8.DecodeLastRuneInString(haystack[:p+1])
			p -= size - 1
			candidate = fold || haystack[p] == n0
		}
		if candidate && charPrefixLen(haystack[p:], needle, fold) >= 0 {
			return ci
		}
	}
	return -1
}

// charPrefixLen reports whether the characters of needle match the leading
// characters of s, compared one character at a time with types.CharEqual. It
// returns the byte length of the matched prefix of s, or -1.
func charPrefixLen(s, needle string, fold bool) int {
	p := 0
	for q := 0; q < len(needle); {
		if p >= len(s) {
			return -1
		}
		sb, nb := s[p], needle[q]
		if sb < utf8.RuneSelf && nb < utf8.RuneSelf {
			if sb != nb && (!fold || asciiLower(sb) != asciiLower(nb)) {
				return -1
			}
			p++
			q++
			continue
		}
		ss, ns := charSize(s, p), charSize(needle, q)
		if !types.CharEqual(s[p:p+ss], needle[q:q+ns], fold) {
			return -1
		}
		p += ss
		q += ns
	}
	return p
}

// builtinRindex finds the last occurrence of needle in haystack
// rindex(haystack, needle [, case_matters [, offset]]) -> int
// offset is 0 or negative; specifies end position for search (from end of string)
func builtinRindex(ctx *Execution, args []types.Value) types.Result {
	caseSensitive := false
	if len(args) >= 3 {
		caseSensitive = args[2].Truthy()
	}

	haystack, needle := args[0].Str(), args[1].Str()
	hayLen, needleLen := args[0].StrCharLen(), args[1].StrCharLen()

	// Handle offset (4th argument)
	// offset <= 0: specifies search end position (length + offset)
	// offset > 0: invalid
	endPos := hayLen // Default: search whole string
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
		endPos = hayLen + offset
		if endPos < 0 {
			return types.Ok(types.NewInt(0))
		}
	}
	if endPos < needleLen {
		return types.Ok(types.NewInt(0))
	}

	// The last match ending at or before endPos starts at or before
	// endPos - needleLen. found is its 0-based character index, or -1.
	var found int
	switch {
	case needleLen == 0:
		found = endPos
	case hayLen == len(haystack) && needleLen == len(needle):
		// Every character is one byte, so character indexes are byte offsets.
		if caseSensitive {
			found = strings.LastIndex(haystack[:endPos], needle)
		} else {
			found = lastIndexFoldSingleByte(haystack[:endPos], needle)
		}
	default:
		found = lastSearchChars(haystack, needle, !caseSensitive, hayLen, endPos-needleLen)
	}
	return types.Ok(types.NewInt(int64(found + 1))) // 1-based; 0 when not found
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
			delim = args[1].Str()[:1]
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

	// Charge each retained piece against the list limit before constructing it.
	emptyStringBytes := types.ValueBytes(types.NewStr(""))
	var values []types.Value
	consumed := 0
	for part := range strings.SplitSeq(s, delim) {
		consumed += len(part) + len(delim)
		if !adjacent && part == "" {
			continue
		}
		if limit > 0 {
			if remaining < emptyStringBytes || len(part) > remaining-emptyStringBytes {
				return ctx.spaceResult()
			}
			remaining -= emptyStringBytes + len(part)
		}
		// Once enough pieces have been seen, use their density to reduce
		// slice growth. Bound the speculative capacity for uneven inputs.
		if len(values) == 32 {
			estimated := min(len(s)/(consumed/(len(values)+1)), 2048)
			if limit > 0 {
				estimated = min(estimated, len(values)+1+remaining/emptyStringBytes)
			}
			if estimated > cap(values) {
				values = slices.Grow(values, estimated-len(values))
			}
		}
		values = append(values, types.NewStr(part))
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

	elems := list.Elements()
	limit := ctx.Session.maxStringConcatFor(ctx.Context)
	if limit <= 0 {
		limit = math.MaxInt
	}
	length, tooLong := 0, false
	for i, elem := range elems {
		if elem.Type() != types.TYPE_STR {
			return types.Err(types.E_TYPE)
		}
		// Keep validating types after the result is known to be too long.
		if tooLong {
			continue
		}
		if i > 0 {
			if len(delimiter) > limit-length {
				tooLong = true
				continue
			}
			length += len(delimiter)
		}
		size := len(elem.Str())
		if size > limit-length {
			tooLong = true
			continue
		}
		length += size
	}
	if tooLong {
		return ctx.spaceResult()
	}
	if len(elems) == 1 {
		return types.Ok(elems[0])
	}
	var result strings.Builder
	result.Grow(length)
	for i, elem := range elems {
		if i > 0 {
			result.WriteString(delimiter)
		}
		result.WriteString(elem.Str())
	}
	return types.Ok(types.NewStr(result.String()))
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
//
// Each character of str that equals (types.CharEqual) a character of from is
// replaced by the to character at the same position; when several characters
// of from match, the last one wins. A match past the end of to deletes the
// character, and extra characters of to are ignored. Case-insensitively, the
// replacement takes the case of the character it replaces.
func builtinStrtr(ctx *Execution, args []types.Value) types.Result {
	caseSensitive := false
	if len(args) == 4 {
		caseSensitive = args[3].Truthy()
	}

	s, from, to := args[0].Str(), args[1].Str(), args[2].Str()
	limit := ctx.Session.maxStringConcatFor(ctx.Context)

	// Empty from string - return unchanged
	if from == "" {
		if limit > 0 && len(s) > limit {
			return ctx.spaceResult()
		}
		return types.Ok(args[0])
	}

	if args[0].StrIsSingleByte() && args[1].StrIsSingleByte() && args[2].StrIsSingleByte() {
		result := strtrSingleByte(s, from, to, caseSensitive)
		if limit > 0 && len(result) > limit {
			return ctx.spaceResult()
		}
		return types.Ok(types.NewStr(result))
	}

	// Use an indexed lookup for longer mappings. Assign in order so the last
	// equivalent source character supplies the replacement (or deletes it).
	const smallMappingSize = 16
	var smallMapping [smallMappingSize]rune
	fromKeys := smallMapping[:0]
	largeMapping := args[1].StrCharLen() > smallMappingSize
	var asciiIndex [utf8.RuneSelf]int
	fromIndex := make(map[rune]int)
	for q, i := 0, 0; q < len(from); i++ {
		key, _, size := strtrCharKey(from, q, !caseSensitive)
		switch {
		case !largeMapping:
			fromKeys = append(fromKeys, key)
		case key >= 0 && key < utf8.RuneSelf:
			asciiIndex[key] = i + 1
		default:
			fromIndex[key] = i + 1
		}
		q += size
	}
	toChars := types.SplitChars(to)

	var result strings.Builder
	if limit > 0 {
		result.Grow(min(len(s), limit))
	} else {
		result.Grow(len(s))
	}
	appendPart := func(part string) bool {
		if limit > 0 && len(part) > limit-result.Len() {
			return false
		}
		result.WriteString(part)
		return true
	}
	// s[last:p] is untranslated text not yet copied to result.
	last := 0
	for p := 0; p < len(s); {
		key, r, size := strtrCharKey(s, p, !caseSensitive)
		matchIdx := -1
		switch {
		case largeMapping && key >= 0 && key < utf8.RuneSelf:
			matchIdx = asciiIndex[key] - 1
		case largeMapping:
			matchIdx = fromIndex[key] - 1
		default:
			for k := len(fromKeys) - 1; k >= 0; k-- {
				if fromKeys[k] == key {
					matchIdx = k
					break
				}
			}
		}
		if matchIdx < 0 {
			p += size
			continue
		}
		if !appendPart(s[last:p]) {
			return ctx.spaceResult()
		}
		// If matchIdx >= len(toChars), the character is deleted
		if matchIdx < len(toChars) {
			replacement := toChars[matchIdx]
			adjusted := rune(-1)
			if !caseSensitive && r >= 0 {
				adjusted = strtrCharWithCase(r, replacement)
			}
			if adjusted >= 0 {
				if limit > 0 && utf8.RuneLen(adjusted) > limit-result.Len() {
					return ctx.spaceResult()
				}
				result.WriteRune(adjusted)
			} else if !appendPart(replacement) {
				return ctx.spaceResult()
			}
		}
		p += size
		last = p
	}
	if !appendPart(s[last:]) {
		return ctx.spaceResult()
	}

	return types.Ok(types.NewStr(result.String()))
}

// strtrCharKey decodes the character at s[p]. key is equal for two characters
// exactly when types.CharEqual(a, b, fold) holds: a valid code point keys as
// itself (lowercased when folding), and an invalid byte, which only ever equals
// the identical byte, keys as a negative number. r is the code point, or -1
// for an invalid byte.
func strtrCharKey(s string, p int, fold bool) (key, r rune, size int) {
	if b := s[p]; b < utf8.RuneSelf {
		r = rune(b)
		size = 1
	} else {
		r, size = utf8.DecodeRuneInString(s[p:])
		if r == utf8.RuneError && size <= 1 {
			return -1 - rune(b), -1, 1
		}
	}
	if fold {
		return unicode.ToLower(r), r, size
	}
	return r, r, size
}

// strtrCharWithCase adjusts a valid replacement to the original case. A
// negative result means the caller must keep the original replacement bytes.
func strtrCharWithCase(original rune, replacement string) rune {
	rr, rsize := utf8.DecodeRuneInString(replacement)
	switch {
	case rr == utf8.RuneError && rsize <= 1:
		return -1
	case unicode.IsUpper(original):
		return unicode.ToUpper(rr)
	case unicode.IsLower(original):
		return unicode.ToLower(rr)
	default:
		return -1
	}
}

// strtrSingleByte is strtr for strings whose characters are all one byte. A
// table built once from from maps each byte to its replacement, so every
// character of s costs one lookup. Bytes at or above 0x80 are invalid
// characters here: they match only themselves and keep no case.
func strtrSingleByte(s, from, to string, caseSensitive bool) string {
	const keep, remove = -1, -2
	var table [256]int16
	for i := range table {
		table[i] = keep
	}
	for k := 0; k < len(from); k++ {
		entry := int16(remove)
		if k < len(to) {
			entry = int16(to[k])
		}
		c := from[k]
		table[c] = entry
		if !caseSensitive {
			switch {
			case 'A' <= c && c <= 'Z':
				table[c+('a'-'A')] = entry
			case 'a' <= c && c <= 'z':
				table[c-('a'-'A')] = entry
			}
		}
	}

	first := 0
	for first < len(s) && table[s[first]] == keep {
		first++
	}
	if first == len(s) {
		return s
	}

	var result strings.Builder
	result.Grow(len(s))
	result.WriteString(s[:first])
	for i := first; i < len(s); i++ {
		c := s[i]
		switch entry := table[c]; entry {
		case keep:
			result.WriteByte(c)
		case remove:
		default:
			out := byte(entry)
			if !caseSensitive {
				switch {
				case 'A' <= c && c <= 'Z' && 'a' <= out && out <= 'z':
					out -= 'a' - 'A'
				case 'a' <= c && c <= 'z' && 'A' <= out && out <= 'Z':
					out += 'a' - 'A'
				}
			}
			result.WriteByte(out)
		}
	}
	return result.String()
}

// replaceAllCaseInsensitive performs case-insensitive string replacement,
// matching character by character and copying unmatched characters' raw bytes.
// It returns ctx.CheckStringLimit's error when the result would be over the
// string limit, and stops building at the replacement that would pass it.
// singleByte says every character of s and old is one byte, so they can be
// compared bytewise.
func replaceAllCaseInsensitive(ctx *Execution, s, old, new string, singleByte bool) (string, types.ErrorCode) {
	if old == "" {
		return s, ctx.CheckStringLimit(len(s))
	}
	var result strings.Builder
	// s[last:start] is unmatched text not yet copied to result.
	last := 0
	for last < len(s) {
		// The next match starts at byte start and is n bytes long.
		start, n := -1, 0
		if singleByte {
			if k := indexFoldSingleByte(s[last:], old); k >= 0 {
				start, n = last+k, len(old)
			}
		} else {
			if k, size := indexFoldChar(s[last:], old); k >= 0 {
				start, n = last+k, size
			}
		}
		if start < 0 {
			break
		}
		if last == 0 {
			result.Grow(len(s))
		}
		result.WriteString(s[last:start])
		if errCode := ctx.CheckStringLimit(result.Len() + len(new)); errCode != types.E_NONE {
			return "", errCode
		}
		result.WriteString(new)
		last = start + n
	}
	if last == 0 {
		if errCode := ctx.CheckStringLimit(len(s)); errCode != types.E_NONE {
			return "", errCode
		}
		return s, types.E_NONE
	}
	result.WriteString(s[last:])

	// Unmatched characters are not checked as they are copied: they add at
	// most len(s) bytes.
	if errCode := ctx.CheckStringLimit(result.Len()); errCode != types.E_NONE {
		return "", errCode
	}
	return result.String(), types.E_NONE
}

func indexFoldChar(s, old string) (start, size int) {
	lo, up := asciiLower(old[0]), asciiUpper(old[0])
	anyASCIIMayMatch := old[0] >= utf8.RuneSelf
	for q := 0; q < len(s); q += charSize(s, q) {
		if foldedCharPrefixCandidate(s[q], lo, up, anyASCIIMayMatch) {
			if n := charPrefixLen(s[q:], old, true); n >= 0 {
				return q, n
			}
		}
	}
	return -1, 0
}

// ============================================================================
// LAYER 8.1: REGEX BUILTINS
// ============================================================================

// Go regexps reject malformed UTF-8 in patterns and treat every bad subject
// byte as RuneError. Give each raw byte its own private-use rune when the
// pattern contains such bytes. Each still occupies one MOO character, so
// index the converted text but return the original subject in the match.
func mooMatchInputs(subject types.Value, pattern string) (types.Value, string) {
	if utf8.ValidString(pattern) {
		return subject, pattern
	}
	return types.NewStr(mooRegexpText(subject.Str())), mooRegexpText(pattern)
}

func mooRegexpText(s string) string {
	var out strings.Builder
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		if r == utf8.RuneError && size == 1 {
			r = 0xf0000 + rune(s[0])
		}
		out.WriteRune(r)
		s = s[size:]
	}
	return out.String()
}

// builtinMatch implements match(subject, pattern [, case_matters]) -> list
// MOO-style regex matching. Returns {start, end, subs, subject} or {} if no match.
func builtinMatch(ctx *Execution, args []types.Value) types.Result {
	if args[1].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	text, pattern := mooMatchInputs(args[0], args[1].Str())
	subject := text.Str()

	// Case-insensitive by default; truthy third argument enables case-sensitive matching.
	caseSensitive := false
	if len(args) > 2 {
		caseSensitive = args[2].Truthy()
	}

	// MOO treats braces, parentheses, pipes and backslashes literally.
	// Keep Unicode folding and invalid bytes on the regexp path.
	if pattern != "" && !strings.ContainsAny(pattern, "%.*+?[^$") && pcreIsASCII(pattern) && pcreIsASCII(subject) {
		var pos int
		if caseSensitive {
			pos = strings.Index(subject, pattern)
		} else {
			pos = indexFoldSingleByte(subject, pattern)
		}
		if pos < 0 {
			return types.Ok(types.NewEmptyList())
		}
		return types.Ok(buildMatchResult(args[0], types.NewCharView(text), []int{pos, pos + len(pattern)}))
	}

	re, err := cachedMOOPattern(pattern, caseSensitive, false)
	if err != nil {
		return types.Err(types.E_INVARG)
	}

	loc, err := re.findMatch(subject)
	if err != nil {
		return types.Err(types.E_QUOTA)
	}
	if loc == nil {
		// No match - return empty list
		return types.Ok(types.NewEmptyList())
	}

	return types.Ok(buildMatchResult(args[0], types.NewCharView(text), loc))
}

// builtinRmatch implements rmatch(subject, pattern [, case_matters]) -> list
// Like match but finds the last occurrence.
func builtinRmatch(ctx *Execution, args []types.Value) types.Result {
	if args[1].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	text, pattern := mooMatchInputs(args[0], args[1].Str())
	subject := text.Str()

	// Case-insensitive by default; truthy third argument enables case-sensitive matching.
	caseSensitive := false
	if len(args) > 2 {
		caseSensitive = args[2].Truthy()
	}

	re, err := cachedMOORightmostPattern(pattern, caseSensitive)
	if err != nil {
		return types.Err(types.E_INVARG)
	}
	view := types.NewCharView(text)
	if scan := re.anchored; scan != nil {
		// Try cheap anchored starts before the greedy-prefix search. Only
		// patterns independent of the preceding character have this scan.
		loc, finished := rmatchBudgetedScan(subject, view, scan)
		if finished {
			if loc == nil {
				return types.Ok(types.NewEmptyList())
			}
			return types.Ok(buildMatchResult(args[0], view, loc))
		}
	}

	loc, err := re.find(subject)
	if err != nil {
		return types.Err(types.E_QUOTA)
	}
	if loc == nil {
		return types.Ok(types.NewEmptyList())
	}
	if re.extended != nil {
		return types.Ok(buildMatchResult(args[0], view, loc))
	}
	// Drop the greedy-prefix match and promote its wrapper capture to the full
	// match. The remaining captures are the original MOO pattern's captures.
	loc[0], loc[1] = loc[2], loc[3]
	copy(loc[2:], loc[4:])
	loc = loc[:len(loc)-2]

	return types.Ok(buildMatchResult(args[0], view, loc))
}

// rmatchBudgetedScan runs rmatchScan with the budget for subject. Every
// subject is budgeted: an unbounded anchored attempt walks its whole suffix,
// so an unbudgeted backward scan is quadratic, multi-byte subjects included
// (#2590).
func rmatchBudgetedScan(subject string, view types.CharView, re *mooRegexp) (loc []int, finished bool) {
	return rmatchScan(subject, view, re, 4+len(subject)/64)
}

// rmatchScan tries the anchored pattern re at each start in subject from the
// end toward the beginning, stepping by character, and returns the first
// match with offsets into subject. Starts whose first byte cannot begin a
// match are skipped. A non-negative budget is spent by rmatchAttemptCost
// before each attempt. When it would go negative and the attempts left,
// priced by rmatchScanCost, cost more than len(subject) units, the scan stops
// and reports finished false; otherwise it finishes unbudgeted. Multi-byte
// subjects are priced as if every byte started a character, so a pattern
// without a window is overpriced there and falls back sooner (#2590).
//
// A pattern whose matches span at most maxLen characters is tried on the next
// maxLen+1 characters only: the match cannot reach further, and the one
// character past its longest reach is all an end-of-line or word-boundary
// assertion there looks at, so the result is the same as on the whole suffix.
//
// The budget and costs are in units of about 34 ns, what an anchored attempt
// spends per byte it walks; the greedy-prefix search costs at least 43 ns per
// subject byte plus a fixed cost. A budget of 4 + len(subject)/64 therefore
// and the one pricing pass (about 1 ns per byte) bound the work a fallback
// throws away at about 136 ns plus 4% of that search.
func rmatchScan(subject string, view types.CharView, re *mooRegexp, budget int) (loc []int, finished bool) {
	for k := view.Len(); k >= 0; k-- {
		i := view.ByteOffset(k)
		if re.firstBytes != nil && (i == len(subject) || !re.firstBytes[subject[i]]) {
			continue
		}
		if budget >= 0 {
			budget -= rmatchAttemptCost(re, len(subject)-i)
			if budget < 0 {
				if rmatchScanCost(subject, re, i, len(subject)) > len(subject) {
					return nil, false
				}
			}
		}
		end := len(subject)
		if re.maxLen >= 0 && re.maxLen < view.Len()-k {
			end = view.ByteOffset(k + re.maxLen + 1)
		}
		if loc := re.findFrom(subject[:end], i); loc != nil {
			return loc, true
		}
	}
	return nil, true
}

// rmatchAttemptCost prices one anchored attempt of re on an ASCII suffix of
// n bytes in rmatchScan's units: a fixed 2 (about 62 ns) plus, for a pattern
// of bounded match length, the backtracker's at most progLen visits per byte
// of its maxLen+1 byte window, or else every byte of the suffix walked and
// the backtracker's visited bitset of progLen*(n+1) bits cleared.
func rmatchAttemptCost(re *mooRegexp, n int) int {
	if re.maxLen >= 0 {
		return 2 + re.progLen*min(n, re.maxLen+1)/8
	}
	return 2 + n + n*re.progLen/8192
}

// rmatchScanCost sums rmatchAttemptCost over every start from from down to 0
// that rmatchScan would try on the ASCII subject, stopping once the sum passes
// limit.
func rmatchScanCost(subject string, re *mooRegexp, from, limit int) int {
	if re.firstBytes == nil {
		return limit + 1
	}
	total := 0
	for i := from; i >= 0 && total <= limit; i-- {
		if re.firstBytes[subject[i]] {
			total += rmatchAttemptCost(re, len(subject)-i)
		}
	}
	return total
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
	// Match markers are signed C int positions, including the unused (0,-1) pair.
	marker := func(v types.Value) int { return int(int32(v.Int())) }
	startVal := marker(matchResult.Get(1))
	if matchResult.Get(2).Type() != types.TYPE_INT {
		return types.Err(types.E_INVARG)
	}
	endVal := marker(matchResult.Get(2))

	subs := matchResult.Get(3)
	if subs.Type() != types.TYPE_LIST || subs.Len() != 9 {
		return types.Err(types.E_INVARG)
	}

	subject := matchResult.Get(4)
	if subject.Type() != types.TYPE_STR {
		return types.Err(types.E_INVARG)
	}
	subjectLen := subject.StrCharLen()
	validRange := func(start, end int) bool {
		if start == 0 && end == -1 {
			return true
		}
		return start >= 1 && start <= subjectLen+1 && end >= 0 && end <= subjectLen && start-1 <= end
	}

	if !validRange(startVal, endVal) {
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
		start := marker(groupRange.Get(1))
		end := marker(groupRange.Get(2))
		if !validRange(start, end) {
			return types.Err(types.E_INVARG)
		}
		groupRanges[i-1] = [2]int{start, end}
	}

	var subjectView types.CharView
	indexed := false
	extract := func(start, end int) string {
		// Empty ranges and the unused marker both have no text to extract.
		if start-1 == end {
			return ""
		}
		if !indexed {
			subjectView = types.NewCharView(subject)
			indexed = true
		}
		return subjectView.Slice(start-1, end)
	}

	// Process template and substitute %N with captured groups.
	var result strings.Builder
	limit := ctx.Session.maxStringConcatFor(ctx.Context)
	size := len(template)
	if limit > 0 {
		size = min(size, limit)
	}
	result.Grow(size)
	for i := 0; i < len(template); {
		var piece string
		if template[i] != '%' {
			end := strings.IndexByte(template[i:], '%')
			if end < 0 {
				end = len(template) - i
			}
			piece = template[i : i+end]
			i += end
		} else {
			i++
			if i == len(template) {
				return types.Err(types.E_INVARG)
			}
			switch escape := template[i]; {
			case escape == '%':
				piece = "%"
			case escape == '0':
				piece = extract(startVal, endVal)
			case escape >= '1' && escape <= '9':
				groupRange := groupRanges[escape-'1']
				piece = extract(groupRange[0], groupRange[1])
			default:
				return types.Err(types.E_INVARG)
			}
			i++
		}
		if limit > 0 && len(piece) > limit-result.Len() {
			return ctx.spaceResult()
		}
		result.WriteString(piece)
	}

	return types.Ok(types.NewStr(result.String()))
}

// unusedMatchGroup is the {0, -1} range of a capture group that took no part
// in a match. Lists are immutable values, so every match result shares it.
var unusedMatchGroup = types.NewList2(types.NewInt(0), types.NewInt(-1))

// buildMatchResult converts regexp byte offsets into MOO's 1-based character
// positions. Go's regexp matches only at rune boundaries and treats an invalid
// byte as a one-byte rune, so every offset starts a character.
func buildMatchResult(subject types.Value, cv types.CharView, loc []int) types.Value {
	start := types.NewInt(int64(cv.CharIndexOfByte(loc[0]) + 1))
	end := types.NewInt(int64(cv.CharIndexOfByte(loc[1])))
	var subs [9]types.Value
	for i := range subs {
		offset := (i + 1) * 2
		if offset+1 >= len(loc) || loc[offset] < 0 {
			subs[i] = unusedMatchGroup
			continue
		}
		subStart := types.NewInt(int64(cv.CharIndexOfByte(loc[offset]) + 1))
		subEnd := types.NewInt(int64(cv.CharIndexOfByte(loc[offset+1])))
		subs[i] = types.NewList2(subStart, subEnd)
	}
	return types.NewList4(start, end, types.NewList9(subs), subject)
}

// errMOOPatternMisplacedEOL reports a '$' that Toast's regex compiler rejects.
var errMOOPatternMisplacedEOL = errors.New("misplaced $ in MOO pattern")

const (
	mooWord           = "[a-zA-Z0-9]"
	mooNonWord        = "[^a-zA-Z0-9]"
	mooWordStart      = "(?<!" + mooWord + ")(?=" + mooWord + ")"
	mooWordEnd        = "(?<=" + mooWord + ")(?!" + mooWord + ")"
	mooAssertBoundary = "(?-i:\\A|\\z|" + mooWordStart + "|" + mooWordEnd + ")"
	mooAssertInterior = "(?-i:(?<=" + mooNonWord + ")(?=" + mooWord + ")|(?<=" + mooWord + ")(?=" + mooNonWord + "))"
	mooAssertStart    = "(?-i:" + mooWordStart + ")"
	mooAssertEnd      = "(?-i:" + mooWordEnd + ")"
)

// translateMOOPattern returns a pattern for RE2, or for the extended engine
// when it needs word assertions or numbered backreferences.
func translateMOOPattern(pattern string, caseSensitive bool) (string, bool, error) {
	return translateMOORegexp(pattern, caseSensitive, false)
}

// The stock compiler can keep a single failure point for a straight-line
// loop if the following start map is disjoint from its first character.
// A register reference contributes no character to that map, even when
// reached through capture closes. A branch or nested repeat needs its own
// failure points and must retain normal backtracking.
func mooCommitBeforeReference(atom []byte, tail string) bool {
	for strings.HasPrefix(tail, "%)") {
		tail = tail[2:]
	}
	if len(tail) < 2 || tail[0] != '%' || tail[1] < '1' || tail[1] > '9' {
		return false
	}
	inClass := false
	for i := 0; i < len(atom); i++ {
		switch atom[i] {
		case '\\':
			i++
		case '[':
			inClass = true
		case ']':
			inClass = false
		case '*', '+', '?', '|':
			if !inClass {
				return false
			}
		}
	}
	return true
}

// For the reverse search's first-byte map, word assertions consume nothing
// and a reachable backreference admits the terminating zero byte. Project
// these extended constructs to RE2 only for that analysis.
func translateMOORegexp(pattern string, caseSensitive, firstBytesOnly bool) (string, bool, error) {
	return translateMOOForSearch(pattern, caseSensitive, firstBytesOnly, false)
}

func translateMOOForSearch(pattern string, caseSensitive, firstBytesOnly, reverse bool) (string, bool, error) {
	topAlternative := false
	result := make([]byte, 0, len(pattern))
	extended := false
	beginning := true // start of pattern, group, or alternative
	captures, maxReference := 0, 0
	i := 0
	atomStart := 0
	var groupStarts []int
	// A forwarded backslash can quote the opening bracket after
	// percent translation has already copied the whole bracket span.
	verbatimUntil := 0
	for i < len(pattern) {
		if strings.ContainsRune("*+?", rune(pattern[i])) {
			if beginning {
				return "", false, errors.New("quantifier without an atom in MOO pattern")
			}
			end := i + 1
			for end < len(pattern) && strings.ContainsRune("*+?", rune(pattern[end])) {
				end++
			}
			if !firstBytesOnly && end == i+1 && pattern[i] != '?' && mooCommitBeforeReference(result[atomStart:], pattern[end:]) {
				// An atomic group commits the last successful iteration
				// without adding a numbered capture.
				result = slices.Insert(result, atomStart, '(', '?', '>')
				result = append(result, pattern[i], ')')
				extended = true
				i = end
				continue
			}
			// Each additional quantifier applies greedily to the preceding
			// expression, including its quantifier.
			if end-i > 1 {
				groups := strings.Repeat("(?:", end-i-1)
				result = slices.Insert(result, atomStart, []byte(groups)...)
			}
			result = append(result, pattern[i])
			for i++; i < end; i++ {
				result = append(result, ')', pattern[i])
			}
			continue
		}
		atomStart = len(result)
		if pattern[i] == '[' {
			var err error
			result, i, err = appendMOORegexpClass(result, pattern, i, caseSensitive)
			if err != nil {
				return "", false, err
			}
			beginning = false
			continue
		}
		if pattern[i] == '%' && i >= verbatimUntil {
			if i+1 == len(pattern) {
				return "", false, errors.New("trailing % in pattern")
			}
			if i+2 == len(pattern) && pattern[i+1] == '\\' {
				// Toast's translation forwards this backslash to its regex
				// compiler, where it has no character to escape.
				return "", false, errors.New("trailing backslash escape in MOO pattern")
			}
			if pattern[i+1] == '\\' {
				// Toast's translation forwards "%\" as a bare backslash, which
				// its regex compiler reads as quoting the first character of
				// whatever the rest of the pattern translates to.
				switch next := pattern[i+2]; next {
				case '\\':
					// The rest translates to "\\": the forwarded backslash
					// quotes one of them (a literal backslash) and the other
					// quotes what follows, as "%\" would.
					result = append(result, `\\`...)
					beginning = false
					pattern = pattern[:i+1] + pattern[i+2:]
					continue
				case '%':
					if i+3 == len(pattern) {
						return "", false, errors.New("trailing % in pattern")
					}
					escaped := pattern[i+3]
					if strings.IndexByte(".*+?[^$|()123456789bB<>wW", escaped) >= 0 {
						// "%X" translates to "\X": a literal backslash, then
						// X unescaped.
						result = append(result, `\\`...)
						beginning = false
						i += 3
						continue
					}
					if escaped == '\\' {
						// "%\" forwards a backslash, which the first one
						// quotes into a literal backslash.
						result = append(result, `\\`...)
						beginning = false
						i += 4
						continue
					}
					if escaped == '0' {
						return "", false, errors.New("invalid match register zero")
					}
					// "%X" translates to "X", quoted: the literal X.
					i += 2
					continue
				case '0':
					// Only a forwarded backslash reaches the compiler as
					// a register reference. Plain %0 remains literal.
					return "", false, errors.New("invalid match register zero")
				case '`':
					result = append(result, `\A`...)
					beginning = false
					i += 3
					continue
				case '\'':
					result = append(result, `\z`...)
					beginning = false
					i += 3
					continue
				case '[':
					// Toast's translation copies the class verbatim, so the
					// forwarded backslash quotes its '['.
					verbatimUntil = mooPatternClassEnd(pattern, i+2)
					if verbatimUntil < 0 {
						return "", false, errors.New("unclosed character class in MOO pattern")
					}
					result = append(result, `\[`...)
					beginning = false
					i += 3
					continue
				default:
					// A quoted character means what "%" before it means.
					pattern = pattern[:i+1] + pattern[i+2:]
					continue
				}
			}
			// MOO regex (ToastStunt's Spencer "rx") uses '%' as the escape
			// character. Only a small set of '% + char' sequences are special;
			// EVERY other one is the literal following character. In particular
			// there are NO Perl-style %d/%s classes: "%d" matches a literal 'd'.
			c := pattern[i+1]
			if firstBytesOnly {
				switch c {
				case 'b', 'B', '<', '>':
					result = append(result, "(?:)"...)
					i += 2
					beginning = false
					continue
				case '1', '2', '3', '4', '5', '6', '7', '8', '9':
					result = append(result, '\x00')
					i += 2
					beginning = false
					continue
				}
			}
			switch c {
			case 'w': // word constituent
				result = append(result, "(?-i:"+mooWord+")"...)
			case 'W': // non-word constituent
				result = append(result, "(?-i:"+mooNonWord+")"...)
			case 'b': // buffer edge or word transition
				extended = true
				result = append(result, mooAssertBoundary...)
			case 'B': // interior word transition
				extended = true
				result = append(result, mooAssertInterior...)
			case '<': // beginning of a word
				extended = true
				result = append(result, mooAssertStart...)
			case '>': // end of a word
				extended = true
				result = append(result, mooAssertEnd...)
			case '(': // start capture group
				captures++
				groupStarts = append(groupStarts, atomStart)
				result = append(result, '(')
			case ')': // end capture group
				if len(groupStarts) == 0 {
					return "", false, errors.New("unmatched close parenthesis in MOO pattern")
				}
				atomStart = groupStarts[len(groupStarts)-1]
				groupStarts = groupStarts[:len(groupStarts)-1]
				result = append(result, ')')
			case '|': // alternation
				result = append(result, '|')
				if len(groupStarts) == 0 {
					topAlternative = true
				}
			case '1', '2', '3', '4', '5', '6', '7', '8', '9':
				extended = true
				maxReference = max(maxReference, int(c-'0'))
				result = append(result, '\\', 'k', '<', c, '>')
			default:
				// Any other escaped char is that literal character.
				_, size := utf8.DecodeRuneInString(pattern[i+1:])
				result = append(result, regexp.QuoteMeta(pattern[i+1:i+1+size])...)
				i += size - 1
			}
			beginning = c == '(' || c == '|'
			i += 2
		} else {
			c := pattern[i]
			if c == '^' && !beginning {
				return "", false, errors.New("misplaced ^ in MOO pattern")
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
				result = append(result, '\\')
			}
			_, size := utf8.DecodeRuneInString(pattern[i:])
			result = append(result, pattern[i:i+size]...)
			beginning = false
			i += size
			// The line anchor has lower precedence than repetition.
			// The following operators have an empty operand at their
			// own level, so they leave the assertion mandatory.
			if c == '^' {
				for i < len(pattern) && strings.ContainsRune("*+?", rune(pattern[i])) {
					i++
				}
			}
		}
	}
	translated := string(result)
	// A leading buffer assertion constrains the initial search offset,
	// which is the end in reverse. A top-level branch or repetition
	// puts a jump before that assertion in the stock program.
	if reverse && !topAlternative && strings.HasPrefix(translated, `\A`) &&
		(len(translated) == 2 || !strings.ContainsRune("*+?", rune(translated[2]))) {
		translated = `\z` + translated
	}
	if maxReference > captures {
		// Toast compiles references to undefined registers successfully.
		// Define them in an unreachable branch so the engine does likewise
		// and attempts to match those registers fail at execution time.
		translated = "(?:" + translated + ")(?:(?!)" + strings.Repeat("()", maxReference-captures) + ")?"
	}
	return translated, extended, nil
}

// mooPatternClassEnd returns the exclusive end of a bracket expression
// in the percent translation pass, or -1 when it is unterminated.
func mooPatternClassEnd(pattern string, start int) int {
	i := start + 1
	if i < len(pattern) && pattern[i] == '^' {
		i++
	}
	if i < len(pattern) && pattern[i] == ']' {
		i++
	}
	end := strings.IndexByte(pattern[i:], ']')
	if end < 0 {
		return -1
	}
	return i + end + 1
}

func appendMOORegexpClass(result []byte, pattern string, start int, caseSensitive bool) ([]byte, int, error) {
	result = append(result, '[')
	i := start + 1
	if i < len(pattern) && pattern[i] == '^' {
		result = append(result, '^')
		i++
	}
	first := i
	var previous rune = -1
	inRange := false
	for i < len(pattern) && (pattern[i] != ']' || i == first) {
		member, size := utf8.DecodeRuneInString(pattern[i:])
		i += size
		if !caseSensitive && 'A' <= member && member <= 'Z' {
			member += 'a' - 'A'
		}
		switch {
		case inRange:
			// The first endpoint was already included as a member.
			// The stock engine folds the subject before consulting
			// the class. No input can reach A..Z after ASCII folding.
			// Leaving those bytes in a range would let the regexp
			// engine admit their lowercase counterparts as well.
			if !caseSensitive && previous < 'A' && member > 'Z' {
				if previous < '@' {
					result = append(result, '-', '@')
				}
				result = appendMOORegexpClassMember(result, '[')
				previous = '['
			}
			if previous < member {
				result = append(result, '-')
				result = appendMOORegexpClassMember(result, member)
			}
			previous = -1
			inRange = false
		case member == '-' && previous >= 0:
			inRange = true
		default:
			result = appendMOORegexpClassMember(result, member)
			previous = member
		}
	}
	if i == len(pattern) {
		return nil, 0, errors.New("unclosed character class in MOO pattern")
	}
	if inRange {
		result = appendMOORegexpClassMember(result, '-')
	}
	return append(result, ']'), i + 1, nil
}

func appendMOORegexpClassMember(result []byte, member rune) []byte {
	if strings.ContainsRune("[]^-\\", member) {
		result = append(result, '\\')
	}
	return utf8.AppendRune(result, member)
}

func stringsDescriptors() []Descriptor {
	return []Descriptor{
		function("length", Pure, builtinLength, 1, 1, -1),
		function("strsub", Ambient, builtinStrsub, 3, 4, 2, 2, 2, -1).repeatable(),
		function("strtr", Ambient, builtinStrtr, 3, 4, 2, 2, 2, -1).memoized(),
		function("index", Pure, builtinIndex, 2, 4, 2, 2, -1, 0),
		function("rindex", Pure, builtinRindex, 2, 4, 2, 2, -1, 0),
		function("strcmp", Pure, builtinStrcmp, 2, 2, 2, 2),
		function("upcase", Pure, builtinUpcase, 1, 1, 2).plainArityError().hidden().withCapability(config.BarnExtensions),
		function("downcase", Pure, builtinDowncase, 1, 1, 2).plainArityError().hidden().withCapability(config.BarnExtensions),
		function("capitalize", Pure, builtinCapitalize, 1, 1, 2).plainArityError().hidden().withCapability(config.BarnExtensions),
		function("explode", Ambient, builtinExplode, 1, 3, 2, 2, argFlag).memoized(),
		function("implode", Ambient, builtinImplode, 1, 2, 4, 2).plainArityError().hidden().withCapability(config.BarnExtensions),
		function("trim", Pure, builtinTrim, 1, 2, 2, 2).plainArityError().hidden().withCapability(config.BarnExtensions),
		function("ltrim", Pure, builtinLtrim, 1, 2, 2, 2).plainArityError().hidden().withCapability(config.BarnExtensions),
		function("rtrim", Pure, builtinRtrim, 1, 2, 2, 2).plainArityError().hidden().withCapability(config.BarnExtensions),
		function("match", Pure, builtinMatch, 2, 3, 2, 2, -1),
		function("rmatch", Pure, builtinRmatch, 2, 3, 2, 2, -1),
		function("substitute", Ambient, builtinSubstitute, 2, 2, 2, 4).memoized(),
	}
}
