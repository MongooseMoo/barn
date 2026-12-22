package types

import (
	"encoding/binary"
	"strings"
	"sync/atomic"
	"unicode"
	"unicode/utf8"
	"unsafe"
)

// strRep backs append buffers and splice results with a known character count.
//
// It keeps the copy-on-write / append-in-place builder semantics of the old
// StrValue: several headers may share one backing slice, and watermark lets
// a header atomically claim the next append range without mutating aliases.
type strRep struct {
	val       string
	data      []byte
	watermark *atomic.Int64
	// chars caches the character count (see StrCharLen); 0 means not yet
	// computed, since a non-empty string has at least one character. A rep's
	// content never changes after construction, so the cache stays valid.
	chars int64
}

// NewStr creates a string value.
func NewStr(s string) Value {
	if s == "" {
		return Value{tag: int32(TYPE_STR)}
	}
	return Value{tag: int32(TYPE_STR), ref: unsafe.Pointer(unsafe.StringData(s)), n: uint64(len(s))}
}

// FoldASCII lowercases ASCII letters and preserves every other byte.
func FoldASCII(s string) string {
	firstUpper := -1
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			firstUpper = i
			break
		}
	}
	if firstUpper < 0 {
		return s
	}

	folded := []byte(s)
	for i := firstUpper; i < len(folded); i++ {
		if folded[i] >= 'A' && folded[i] <= 'Z' {
			folded[i] += 'a' - 'A'
		}
	}
	return string(folded)
}

// EqualFoldASCII reports whether FoldASCII(a) == FoldASCII(b) without
// building either folded string.
func EqualFoldASCII(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if ca == cb {
			continue
		}
		if ca >= 'A' && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}

func equalStrings(a, b string) bool {
	if len(a) == 8 && len(b) == 8 {
		left := binary.LittleEndian.Uint64([]byte(a))
		right := binary.LittleEndian.Uint64([]byte(b))
		diff := left ^ right
		if diff == 0 {
			return true
		}
		const caseBits = 0x2020202020202020
		if (left|right)&byteHighBits == 0 {
			if diff&^caseBits == 0 {
				// Each differing byte is the same with bit 5 cleared.
				// ASCII 'A'..'Z' sets the high bit in the first sum
				// and leaves it clear in the second.
				upper := left & right
				letters := (upper + 0x3f3f3f3f3f3f3f3f) &^ (upper + 0x2525252525252525) & byteHighBits
				if (diff<<2)&^letters == 0 {
					return true
				}
			}
			if plainASCIIWords(left, right) {
				return false
			}
		}
		return equalNormalizedStrings(a, b)
	}
	if len(a) != len(b) {
		longer := a
		if len(b) > len(a) {
			longer = b
		}
		// A plain ASCII string has one rune for every byte. The shorter
		// operand cannot gain runes by decoding escapes or folding case.
		if len(longer) == 8 && plainASCIIWords(binary.LittleEndian.Uint64([]byte(longer)), 0) {
			return false
		}
	}
	// Shared storage is already equal at the same length. For short
	// strings with separate storage, compare once in the loop below.
	// Keep the optimized byte comparison for longer identical strings.
	if len(a) == len(b) && (unsafe.StringData(a) == unsafe.StringData(b) || len(a) >= 16 && a == b) {
		return true
	}
	n := min(len(a), len(b))
	if n == 0 {
		return false
	}
	// Check both bounds once before the loop.
	_ = a[n-1]
	_ = b[n-1]
	for i := range n {
		left, right := a[i], b[i]
		if left == right {
			continue
		}
		lower := left | 0x20
		if left^right == 0x20 && lower >= 'a' && lower <= 'z' {
			continue
		}
		// A non-ASCII rune or control escape can match different bytes and
		// can change the length. Check the original strings for UTF-8 validity.
		if left|right >= utf8.RuneSelf || left == '~' || right == '~' {
			return equalNormalizedStrings(a, b)
		}
		return false
	}
	return len(a) == len(b)
}

const byteHighBits = 0x8080808080808080

// plainASCIIWords reports whether every byte is below tilde. Tilde can
// introduce an escape, and bytes above DEL can participate in Unicode folding.
func plainASCIIWords(a, b uint64) bool {
	const twoPerByte = 0x0202020202020202
	// With all bytes below 128, adding two sets the high bit at '~' and DEL.
	return (a|b|(a+twoPerByte)|(b+twoPerByte))&byteHighBits == 0
}

// StringEqualityKey returns the same key for any two strings that compare
// equal under Value.Equal. Callers must still use Equal to resolve collisions.
func StringEqualityKey(value string) string {
	for i := 0; i < len(value); i++ {
		if value[i] >= utf8.RuneSelf || value[i] == '~' {
			return normalizedEqualityKey(value)
		}
	}
	return FoldASCII(value)
}

func normalizedEqualityKey(value string) string {
	value = normalizeBinaryString(value)
	if !utf8.ValidString(value) {
		return FoldASCII(value)
	}
	for _, r := range value {
		if canonicalFoldRune(r) != r {
			var folded strings.Builder
			folded.Grow(len(value))
			for _, next := range value {
				folded.WriteRune(canonicalFoldRune(next))
			}
			return folded.String()
		}
	}
	return value
}

func canonicalFoldRune(r rune) rune {
	// A Unicode fold cycle can include ASCII (Kelvin sign and long s).
	// Give the whole cycle the same lowercase key as the ASCII path.
	if r < utf8.RuneSelf {
		return unicode.ToLower(r)
	}
	canonical := r
	for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
		if next < utf8.RuneSelf {
			return unicode.ToLower(next)
		}
		if next > canonical {
			canonical = next
		}
	}
	return canonical
}

func equalNormalizedStrings(a, b string) bool {
	a, b = normalizeBinaryString(a), normalizeBinaryString(b)
	return EqualFoldASCII(a, b) || equalFoldedUTF8(a, b)
}

func equalFoldedUTF8(a, b string) bool {
	return strings.EqualFold(a, b) && utf8.ValidString(a) && utf8.ValidString(b)
}

func compareFoldedASCII(a, b string) int {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		ca, cb := a[i], b[i]
		if ca >= 'A' && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca < cb {
			return -1
		}
		if ca > cb {
			return 1
		}
	}
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	return 0
}

// strValue boxes an existing strRep into a Value.
func strValue(r *strRep) Value {
	return Value{tag: int32(TYPE_STR), ref: unsafe.Pointer(r)}
}

func growStringCap(needed int) int {
	if needed <= 0 {
		return 0
	}
	capacity := 16
	for capacity < needed {
		capacity *= 2
	}
	return capacity
}

func (s *strRep) byteLen() int {
	if s.data != nil {
		return len(s.data)
	}
	return len(s.val)
}

// str returns a Go string over the immutable contents of this rep.
func (s *strRep) str() string {
	if s.data != nil {
		// StrAppend can only write beyond this slice's length, after claiming
		// that suffix. Every byte visible through the returned string is fixed.
		return unsafe.String(unsafe.SliceData(s.data), len(s.data))
	}
	return s.val
}

// appendedCharCount returns a safe cached count for two non-empty operands,
// or zero when the result must be counted lazily.
func (s *strRep) appendedCharCount(left, right string, other Value) int64 {
	if s == nil {
		return 0
	}
	chars := atomic.LoadInt64(&s.chars)
	if chars == 0 || strJoinMayCombine(left, right) {
		return 0
	}
	// Counting a cold suffix only visits the bytes being appended.
	return chars + int64(other.StrCharLen())
}

// Str returns the string content.
func (v Value) Str() string {
	_ = payloadTag[v.tag^int32(TYPE_STR)]
	if v.n != 0 {
		return unsafe.String((*byte)(v.ref), int(v.n))
	}
	if v.ref == nil {
		return ""
	}
	return (*strRep)(v.ref).str()
}

func (v Value) strByteLen() int {
	if v.n != 0 || v.ref == nil {
		return int(v.n)
	}
	return (*strRep)(v.ref).byteLen()
}

// strJoinMayCombine reports whether a continuation byte could complete a
// malformed rune at the end of left and change the combined character count.
func strJoinMayCombine(left, right string) bool {
	return len(left) > 0 && len(right) > 0 &&
		!utf8.RuneStart(right[0]) && left[len(left)-1] >= utf8.RuneSelf
}

// SpliceStr retains the bytes before prefixEnd and from suffixStart, inserting
// replacement between them. Both offsets are character boundaries in v. The
// caller supplies the total character count of the two retained regions.
func (v Value) SpliceStr(prefixEnd, suffixStart, keptChars int, replacement Value) Value {
	s, insert := v.Str(), replacement.Str()
	if prefixEnd <= suffixStart && s[prefixEnd:suffixStart] == insert {
		return v
	}
	if prefixEnd == 0 && suffixStart == len(s) {
		return replacement
	}
	prefix, suffix := s[:prefixEnd], s[suffixStart:]
	result := prefix + insert + suffix
	if strJoinMayCombine(prefix, insert) || strJoinMayCombine(insert, suffix) ||
		(insert == "" && strJoinMayCombine(prefix, suffix)) {
		return NewStr(result)
	}
	return strValue(&strRep{val: result, chars: int64(keptChars + replacement.StrCharLen())})
}

// StrAppend returns a new string value with other appended. other must be a
// string value. The result may reuse spare capacity after claiming the append
// frontier, leaving all bytes visible to either operand intact.
func (v Value) StrAppend(other Value) Value {
	left, right := v.Str(), other.Str()
	if len(right) == 0 {
		return v
	}
	if len(left) == 0 {
		return other
	}

	rep := v.strRep()
	chars := rep.appendedCharCount(left, right, other)
	n := len(left)
	needed := n + len(right)
	if rep != nil && rep.watermark != nil && cap(rep.data) >= needed &&
		rep.watermark.CompareAndSwap(int64(n), int64(needed)) {
		extended := rep.data[:needed]
		copy(extended[n:], right)
		return strValue(&strRep{data: extended, watermark: rep.watermark, chars: chars})
	}

	// Reserve spare room only after a previous append on the left.
	// Prepending a fresh prefix never reuses the right operand's buffer.
	capacity := needed
	if rep != nil && rep.watermark != nil {
		capacity = growStringCap(needed)
	}
	buf := make([]byte, n, capacity)
	copy(buf, left)
	buf = append(buf, right...)
	wm := new(atomic.Int64)
	wm.Store(int64(needed))
	return strValue(&strRep{data: buf, watermark: wm, chars: chars})
}

// ListIndexOfString returns the first string match (one-based), or zero.
// The receiver must be a list.
func (v Value) ListIndexOfString(needle string, caseMatters bool) int {
	items := v.sliceList().elements
	if caseMatters {
		for i, item := range items {
			if item.tag == int32(TYPE_STR) && item.Str() == needle {
				return i + 1
			}
		}
		return 0
	}
	for i, item := range items {
		if item.tag == int32(TYPE_STR) && equalStrings(needle, item.Str()) {
			return i + 1
		}
	}
	return 0
}
