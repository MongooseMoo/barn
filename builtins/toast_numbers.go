package builtins

import (
	"math"
	"strconv"
	"strings"
)

// cIsSpace is C isspace() in the C locale.
func cIsSpace(c byte) bool {
	return c == ' ' || (c >= '\t' && c <= '\r')
}

// toastParseNumber is Toast's parse_number (numbers.cc:64-81):
// strtoimax base 10 (leading isspace, sign, digits, clamped on overflow),
// with a strtod retry at a decimal point, exponent, or absent integer prefix
// when tryFloat is set. Only ASCII spaces may follow the number.
func toastParseNumber(s string, tryFloat bool) (int64, bool) {
	i := 0
	for i < len(s) && cIsSpace(s[i]) {
		i++
	}
	neg := false
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		neg = s[i] == '-'
		i++
	}
	start := i
	var mag uint64
	overflow := false
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		d := uint64(s[i] - '0')
		if mag > (math.MaxUint64-d)/10 {
			overflow = true
		} else {
			mag = mag*10 + d
		}
		i++
	}
	if tryFloat && (i == start || (i < len(s) && strings.ContainsRune(".eE", rune(s[i])))) {
		f, consumed := cStrtod(s)
		if !toastNumberComplete(s, consumed) {
			return 0, false
		}
		return int64(f), true
	}
	if i == start || !toastNumberComplete(s, i) {
		return 0, false
	}
	switch {
	case neg && (overflow || mag > 1<<63):
		return math.MinInt64, true
	case neg:
		return -int64(mag), true
	case overflow || mag > math.MaxInt64:
		return math.MaxInt64, true
	}
	return int64(mag), true
}

func toastNumberComplete(s string, consumed int) bool {
	return consumed > 0 && strings.TrimLeft(s[consumed:], " ") == ""
}

// toastParseFloat is Toast's parse_float (numbers.cc:116-135): skip ' ', take
// one '-', strtod the rest, allow only ' ' after it, then negate.
func toastParseFloat(s string) (float64, bool) {
	i := 0
	for i < len(s) && s[i] == ' ' {
		i++
	}
	neg := false
	if i < len(s) && s[i] == '-' {
		neg = true
		i++
	}
	f, n := cStrtod(s[i:])
	if !toastNumberComplete(s[i:], n) {
		return 0, false
	}
	if neg {
		f = -f
	}
	return f, true
}

func hasFoldPrefix(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

// cStrtod is glibc strtod in the C locale: it returns the value and the number
// of bytes consumed, 0 when no conversion is performed. It accepts leading
// isspace, a sign, decimal and hexadecimal floats, "inf"/"infinity" and
// "nan"/"nan(chars)", case-insensitively. Overflow gives an infinity.
func cStrtod(s string) (float64, int) {
	i := 0
	for i < len(s) && cIsSpace(s[i]) {
		i++
	}
	sign := 1.0
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		if s[i] == '-' {
			sign = -1
		}
		i++
	}
	rest := s[i:]
	switch {
	case hasFoldPrefix(rest, "infinity"):
		return math.Inf(int(sign)), i + 8
	case hasFoldPrefix(rest, "inf"):
		return math.Inf(int(sign)), i + 3
	case hasFoldPrefix(rest, "nan"):
		n := i + 3
		if n < len(s) && s[n] == '(' {
			j := n + 1
			for j < len(s) && (s[j] == '_' || (s[j] >= '0' && s[j] <= '9') || (s[j]|0x20 >= 'a' && s[j]|0x20 <= 'z')) {
				j++
			}
			if j < len(s) && s[j] == ')' {
				n = j + 1
			}
		}
		return math.Copysign(math.NaN(), sign), n
	}
	if len(rest) > 2 && rest[0] == '0' && (rest[1] == 'x' || rest[1] == 'X') &&
		(isHexDigit(rest[2]) || (rest[2] == '.' && len(rest) > 3 && isHexDigit(rest[3]))) {
		j := 2
		for j < len(rest) && isHexDigit(rest[j]) {
			j++
		}
		if j < len(rest) && rest[j] == '.' {
			j++
			for j < len(rest) && isHexDigit(rest[j]) {
				j++
			}
		}
		mantissa := rest[:j]
		exponent := "p0"
		if j < len(rest) && (rest[j] == 'p' || rest[j] == 'P') {
			k := j + 1
			if k < len(rest) && (rest[k] == '+' || rest[k] == '-') {
				k++
			}
			if k < len(rest) && rest[k] >= '0' && rest[k] <= '9' {
				for k < len(rest) && rest[k] >= '0' && rest[k] <= '9' {
					k++
				}
				exponent = rest[j:k]
				j = k
			}
		}
		f, _ := strconv.ParseFloat(mantissa+exponent, 64)
		return sign * f, i + j
	}
	j := 0
	digits := 0
	for j < len(rest) && rest[j] >= '0' && rest[j] <= '9' {
		j++
		digits++
	}
	if j < len(rest) && rest[j] == '.' {
		j++
		for j < len(rest) && rest[j] >= '0' && rest[j] <= '9' {
			j++
			digits++
		}
	}
	if digits == 0 {
		return 0, 0
	}
	if j < len(rest) && (rest[j] == 'e' || rest[j] == 'E') {
		k := j + 1
		if k < len(rest) && (rest[k] == '+' || rest[k] == '-') {
			k++
		}
		if k < len(rest) && rest[k] >= '0' && rest[k] <= '9' {
			for k < len(rest) && rest[k] >= '0' && rest[k] <= '9' {
				k++
			}
			j = k
		}
	}
	// ParseFloat returns the overflowed infinity or underflowed value with a
	// range error, which is what strtod returns.
	f, _ := strconv.ParseFloat(rest[:j], 64)
	return sign * f, i + j
}
