// Package floattext spells a MOO float the way ToastStunt prints one, both as
// a value (tostr, toliteral) and as a literal in printed code (verb_code):
// printf "%.15g", with ".0" added when the result has no point or exponent.
// It is shared by the runtime value type and the formatter, which may not
// depend on each other.
package floattext

import (
	"bytes"
	"math"
	"strconv"
)

// Format spells f. NaN and the infinities have no literal form in code; as
// values Toast prints them through the same printf (list.cc:461-466), so
// glibc's "inf", "-inf", "nan" and "-nan" get ".0" appended. SQLite results
// are where a MOO value can hold one.
func Format(f float64) string {
	var scratch [32]byte
	return string(Append(scratch[:0], f))
}

// Append writes the same MOO spelling as Format to dst.
func Append(dst []byte, f float64) []byte {
	if math.IsNaN(f) {
		if math.Signbit(f) {
			return append(dst, "-nan.0"...)
		}
		return append(dst, "nan.0"...)
	}
	if math.IsInf(f, 1) {
		return append(dst, "inf.0"...)
	}
	if math.IsInf(f, -1) {
		return append(dst, "-inf.0"...)
	}
	start := len(dst)
	dst = strconv.AppendFloat(dst, f, 'g', 15, 64)
	if !bytes.ContainsAny(dst[start:], ".eE") {
		dst = append(dst, '.', '0')
	}
	return dst
}
