package builtins

import (
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"hash"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/MongooseMoo/barn/types"

	cryptbcrypt "github.com/go-crypt/x/bcrypt"
	//lint:ignore SA1019 RIPEMD-160 is required for string_hash compatibility with Toast.
	"golang.org/x/crypto/ripemd160"
)

// ============================================================================
// CRYPTO AND ENCODING BUILTINS
// ============================================================================

// builtinEncodeBase64 encodes a string to base64
// encode_base64(str [, url_safe]) -> str
// Input string may contain ~XX binary escapes which are decoded first
func builtinEncodeBase64(ctx *Execution, args []types.Value) types.Result {
	str := args[0]
	ok := str.Type() == types.TYPE_STR
	if !ok {
		return types.Err(types.E_TYPE)
	}

	urlSafe := false
	if len(args) == 2 {
		urlSafe = args[1].Truthy()
	}

	// First decode any ~XX escapes in the input
	bytes, hasError := decodeBinaryString(str.Str())
	if hasError {
		return types.Raise(types.NewErr(types.E_INVARG), "Invalid binary string", str)
	}

	var encoded string
	if urlSafe {
		// URL-safe encoding without padding
		encoded = base64.RawURLEncoding.EncodeToString(bytes)
	} else {
		encoded = base64.StdEncoding.EncodeToString(bytes)
	}

	// Toast base64.cc bf_encode_base64 refuses (len / 3) * 4 past the stream
	// maximum, max_string_concat + 1, before encoding.
	if ctx.Session.CheckStringLengthForTask(ctx.Context, len(bytes)/3*4-1) != types.E_NONE {
		return ctx.spaceResult()
	}

	return types.Ok(types.NewStr(encoded))
}

// builtinDecodeBase64 decodes a base64 string
// decode_base64(str [, url_safe]) -> str
// Returns a binary string with ~XX escapes for non-printable bytes
func builtinDecodeBase64(ctx *Execution, args []types.Value) types.Result {
	str := args[0]
	ok := str.Type() == types.TYPE_STR
	if !ok {
		return types.Err(types.E_TYPE)
	}

	urlSafe := false
	if len(args) == 2 {
		urlSafe = args[1].Truthy()
	}

	input := str.Str()
	if message := base64InputError(input, urlSafe); message != "" {
		return types.Raise(types.NewErr(types.E_INVARG), message, str)
	}

	var decoded []byte
	var err error
	if urlSafe {
		decoded, err = decodeToastURLSafeBase64(input)
	} else {
		decoded, err = base64.StdEncoding.DecodeString(input)
	}

	if err != nil {
		return types.Err(types.E_INVARG)
	}
	// Toast base64.cc bf_decode_base64 refuses (len / 4) * 3 past the stream
	// maximum, max_string_concat + 1, once the input is valid.
	if ctx.Session.CheckStringLengthForTask(ctx.Context, str.Len()/4*3-1) != types.E_NONE {
		return ctx.spaceResult()
	}

	// Encode the result as a binary string with ~XX escapes
	return types.Ok(types.NewStr(EncodeRawToBinary(decoded)))
}

// decodeToastURLSafeBase64 decodes an input already checked by base64InputError.
// Toast visits len + len%4 positions and emits bytes only for complete blocks.
func decodeToastURLSafeBase64(input string) ([]byte, error) {
	data := strings.TrimRight(input, "=")
	complete := (len(input) + len(input)%4) / 4 * 4
	if len(data) > complete {
		return base64.RawURLEncoding.DecodeString(data[:complete])
	}
	if len(data) == complete || len(data)%4 >= 2 {
		return base64.RawURLEncoding.DecodeString(data)
	}

	// A completed block with zero or one data digits emits one byte in Toast.
	// Its table maps explicit padding to 90. Use the low six bits (26, 'a')
	// in the first position when needed and apply the second pad's bits below.
	const toastPad = 90
	if len(data)%4 == 0 {
		data += "a"
	}
	decoded, err := base64.RawURLEncoding.DecodeString(data + "A")
	if err != nil {
		return nil, err
	}
	decoded[len(decoded)-1] |= toastPad >> 4
	return decoded, nil
}

// base64InputError mirrors the validation order in ToastStunt's bf_decode_base64.
func base64InputError(input string, urlSafe bool) string {
	symbols := "+/"
	if urlSafe {
		symbols = "-_"
	}

	padding := 0
	for i := range len(input) {
		c := input[i]
		switch {
		case c == '=':
			padding++
		case (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') ||
			(c >= '0' && c <= '9') || c == symbols[0] || c == symbols[1]:
			if padding > 0 {
				return "Pad character in encoded data"
			}
		default:
			return "Invalid character in encoded data"
		}
	}
	if padding > 2 {
		return "Too many pad characters"
	}
	if len(input)-padding == 1 || (!urlSafe && len(input)%4 != 0) {
		return "Invalid length"
	}
	return ""
}

// builtinEncodeBinary converts values to ~XX binary encoding
// encode_binary(str) -> str
// encode_binary(list of strings/ints) -> str
// encode_binary(val1, val2, ...) -> str (varargs)
func builtinEncodeBinary(ctx *Execution, args []types.Value) types.Result {
	if len(args) == 0 {
		return types.Ok(types.NewStr(""))
	}

	ctx.Session.UpdateContextLimits(ctx.Context)
	limit := ctx.MaxStringConcat
	if limit <= 0 {
		limit = math.MaxInt
	}
	remaining := limit
	if !encodeBinaryValues(args, &remaining, nil) {
		return types.Err(types.E_INVARG)
	}
	if remaining < 0 {
		return ctx.spaceResult()
	}
	var result strings.Builder
	result.Grow(limit - remaining)
	encodeBinaryValues(args, nil, &result)
	return types.Ok(types.NewStr(result.String()))
}

// In the first pass, measure the output without building it. Even after
// exceeding the limit, check the remaining value types and integer ranges.
// The second pass receives only valid values whose output size is known.
func encodeBinaryValues(values []types.Value, remaining *int, output *strings.Builder) bool {
	for _, value := range values {
		switch value.Type() {
		case types.TYPE_STR:
			s := value.Str()
			if output != nil {
				appendBinaryRun(output, s)
			} else if len(s) > *remaining {
				*remaining = -1
			} else {
				budget := *remaining - len(s)
				for i := 0; i < len(s) && budget >= 0; i++ {
					budget -= encodedByteSize(s[i]) - 1
				}
				*remaining = budget
			}
		case types.TYPE_INT:
			n := value.Int()
			if n < 0 || n > 255 {
				return false
			}
			if output != nil {
				encodeByte(output, byte(n))
			} else if *remaining >= 0 {
				*remaining -= encodedByteSize(byte(n))
			}
		case types.TYPE_LIST:
			if !encodeBinaryValues(value.Elements(), remaining, output) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// AppendRawToBinary appends raw bytes as MOO binary-string text.
func AppendRawToBinary(result *strings.Builder, data []byte) {
	appendBinaryRun(result, data)
}

// Copy printable spans directly, retaining the original string or byte
// slice until a byte actually needs escaping.
func appendBinaryRun[T string | []byte](result *strings.Builder, data T) {
	start := 0
	for i := 0; i < len(data); i++ {
		if encodedByteSize(data[i]) == 1 {
			continue
		}
		if i > start {
			result.Write([]byte(data[start:i]))
		}
		encodeByte(result, data[i])
		start = i + 1
	}
	if start < len(data) {
		result.Write([]byte(data[start:]))
	}
}

// encodeByte writes a byte to the builder, escaping non-printable chars
func encodeByte(result *strings.Builder, b byte) {
	if encodedByteSize(b) == 3 {
		escaped := [3]byte{'~', hexDigits[b>>4], hexDigits[b&0xF]}
		result.Write(escaped[:])
	} else {
		result.WriteByte(b)
	}
}

func encodedByteSize(b byte) int {
	if b == '~' || b < 32 || b > 126 {
		return 3
	}
	return 1
}

// EncodeRawToBinary converts raw bytes to MOO binary-string text (~XX for
// non-printables, ~7E for '~'). External-byte producers must encode here:
// MOO strings store encoded text, and toliteral emits their bytes unchanged.
func EncodeRawToBinary(data []byte) string {
	var result strings.Builder
	AppendRawToBinary(&result, data)
	return result.String()
}

// encodeRawToBinaryBounded converts raw bytes to MOO binary-string text while
// enforcing limit (> 0) on the encoded byte length. It stops as soon as the
// encoded result would exceed limit.
func encodeRawToBinaryBounded(data []byte, limit int) (string, bool) {
	if limit <= 0 {
		return EncodeRawToBinary(data), true
	}
	var result strings.Builder
	for _, b := range data {
		if encodedByteSize(b) > limit-result.Len() {
			return "", false
		}
		encodeByte(&result, b)
	}
	return result.String(), true
}

const hexDigits = "0123456789ABCDEF"

// builtinDecodeBinary decodes a ~XX binary-encoded string
// decode_binary(str) -> list grouping printable chars as strings, non-printable as ints
// decode_binary(str, truthy) -> list containing each byte as an integer
func builtinDecodeBinary(ctx *Execution, args []types.Value) types.Result {
	str := args[0]
	ok := str.Type() == types.TYPE_STR
	if !ok {
		return types.Err(types.E_TYPE)
	}

	fullyNumeric := len(args) == 2 && args[1].Truthy()

	// Decode the binary string
	var scratch [64]byte
	bytes, hasErr := appendDecodedBinary(scratch[:0], str.Str())
	if hasErr {
		return types.Err(types.E_INVARG)
	}

	if fullyNumeric {
		// Return all bytes as individual integers
		elements := make([]types.Value, len(bytes))
		for i, b := range bytes {
			elements[i] = types.NewInt(int64(b))
		}
		result := types.NewList(elements)
		// Check size limit
		if ctx.Session.CheckListLimitForTask(ctx.Context, result) != types.E_NONE {
			return ctx.spaceResult()
		}
		return types.Ok(result)
	}

	// Group the bytes that decode as text into strings; the others are ints.
	// Count the elements first so the list is one exact allocation, and
	// slice every run from one copy of the decoded bytes.
	count, inRun := 0, false
	for _, b := range bytes {
		if decodesAsText(b) {
			if !inRun {
				count++
				inRun = true
			}
			continue
		}
		count++
		inRun = false
	}
	text := string(bytes)
	elements := make([]types.Value, 0, count)
	runStart := 0
	for i, b := range bytes {
		if decodesAsText(b) {
			continue
		}
		if runStart < i {
			elements = append(elements, types.NewStr(text[runStart:i]))
		}
		elements = append(elements, types.NewInt(int64(b)))
		runStart = i + 1
	}
	if runStart < len(bytes) {
		elements = append(elements, types.NewStr(text[runStart:]))
	}

	result := types.NewList(elements)
	// Check size limit
	if ctx.Session.CheckListLimitForTask(ctx.Context, result) != types.E_NONE {
		return ctx.spaceResult()
	}

	return types.Ok(result)
}

// decodesAsText reports whether decode_binary keeps byte b in a string: Toast
// does for printable ASCII and tab.
func decodesAsText(b byte) bool {
	return b == '\t' || (b >= 32 && b <= 126) || extendedByte(b)
}

// extendedByte reports whether b is text only because strings are bytes.
// Mongoose's ToastStunt lets decode_binary and pcre_replace keep 128 to 254;
// stock ToastStunt does not.
func extendedByte(b byte) bool {
	return types.ByteStrings() && b >= 128 && b <= 254
}

// decodeBinaryString decodes a ~XX encoded string
func decodeBinaryString(s string) ([]byte, bool) {
	return appendDecodedBinary(nil, s)
}

func appendDecodedBinary(result []byte, s string) ([]byte, bool) {
	for {
		escape := strings.IndexByte(s, '~')
		if escape < 0 {
			return append(result, s...), false
		}
		if len(s)-escape < 3 {
			return nil, true
		}
		hi := hexValue(s[escape+1])
		lo := hexValue(s[escape+2])
		if hi < 0 || lo < 0 {
			return nil, true
		}
		if cap(result)-len(result) < len(s) {
			result = slices.Grow(result, len(s))
		}
		result = append(result, s[:escape]...)
		result = append(result, byte(hi<<4|lo))
		s = s[escape+3:]
	}
}

// hexValue returns the value of a hex digit, or -1 if invalid
func hexValue(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'A' && c <= 'F':
		return int(c - 'A' + 10)
	case c >= 'a' && c <= 'f':
		return int(c - 'a' + 10)
	default:
		return -1
	}
}

// builtinCrypt hashes a string (simple placeholder)
// crypt(str [, salt]) -> str
// Implements Unix crypt-style password hashing with support for:
// - MD5 ($1$)
// - SHA256 ($5$)
// - SHA512 ($6$)
// - bcrypt ($2a$, $2x$, $2y$)
func builtinCrypt(ctx *Execution, args []types.Value) types.Result {
	str := args[0]
	ok := str.Type() == types.TYPE_STR
	if !ok {
		return types.Err(types.E_TYPE)
	}

	password := str.Str()

	// Salt is optional - generate random if not provided
	salt := ""
	if len(args) == 2 {
		saltVal := args[1]
		ok := saltVal.Type() == types.TYPE_STR
		if !ok {
			return types.Err(types.E_TYPE)
		}
		salt = saltVal.Str()
	}
	if (strings.HasPrefix(salt, "$5$") || strings.HasPrefix(salt, "$6$")) && strings.HasSuffix(salt, "$") {
		return types.Err(types.E_INVARG)
	}

	// Determine algorithm from salt prefix
	bcryptCost, shaRounds, errCode := cryptWork(salt)
	if errCode != types.E_NONE {
		return types.Err(errCode)
	}
	maxBcryptCost, maxSHARounds := ctx.Session.GetCryptWorkLimits()
	if pending := pendingServerOptions(ctx.Context); pending != nil {
		maxBcryptCost = pending.MaxCryptBcryptCost
		maxSHARounds = pending.MaxCryptSHARounds
	}
	if bcryptCost > maxBcryptCost || shaRounds > maxSHARounds {
		return types.Err(types.E_QUOTA)
	}
	// Charge work before starting it. One tick represents 1,000 SHA rounds or
	// one bcrypt cost-4 work unit, so expensive hashes participate in the
	// task's existing tick budget instead of hiding behind a single opcode.
	workTicks := int64((shaRounds + 999) / 1000)
	if bcryptCost >= 4 {
		workTicks = int64(1) << (bcryptCost - 4)
	}
	if !ctx.ChargeBuiltinTicks(workTicks) {
		return types.Err(types.E_QUOTA)
	}

	result, errCode := cryptPasswordWithPerm(password, salt, ctx.IsWizard())
	if errCode != 0 {
		return types.Err(errCode)
	}
	return types.Ok(types.NewStr(result))
}

// cryptWork returns the caller-controlled work factor encoded in salt.
func cryptWork(salt string) (bcryptCost, shaRounds int, errCode types.ErrorCode) {
	if strings.HasPrefix(salt, "$2a$") || strings.HasPrefix(salt, "$2x$") || strings.HasPrefix(salt, "$2y$") {
		cost, err := parseBcryptPrefixCost(salt)
		if err != nil {
			return 0, 0, types.E_INVARG
		}
		return cost, 0, types.E_NONE
	}
	if strings.HasPrefix(salt, "$5$") {
		_, rounds, _ := parseCryptSalt(salt, "$5$", true, shaCryptSaltLenMax)
		return 0, rounds, types.E_NONE
	}
	if strings.HasPrefix(salt, "$6$") {
		_, rounds, _ := parseCryptSalt(salt, "$6$", true, shaCryptSaltLenMax)
		return 0, rounds, types.E_NONE
	}
	return 0, 0, types.E_NONE
}

// cryptPasswordWithPerm implements crypt with algorithm detection and permission checking
func cryptPasswordWithPerm(password, salt string, isWizard bool) (string, types.ErrorCode) {
	// Parse algorithm and parameters from salt
	if strings.HasPrefix(salt, "$2a$") || strings.HasPrefix(salt, "$2x$") || strings.HasPrefix(salt, "$2y$") {
		// bcrypt - first validate cost range, then check permissions
		cost, err := parseBcryptPrefixCost(salt)
		if err != nil {
			return "", types.E_INVARG
		}
		// Non-wizards can only use Toast's default cost after validation.
		if !isWizard && cost != 5 {
			return "", types.E_PERM
		}
		result, err := cryptBcrypt(password, salt)
		if err != nil {
			return "", types.E_INVARG
		}
		return result, 0
	} else if strings.HasPrefix(salt, "$6$") {
		// SHA512 - non-wizards cannot use custom rounds
		if !isWizard && strings.HasPrefix(salt, "$6$rounds=") {
			return "", types.E_PERM
		}
		result, err := cryptSHA512(password, salt)
		if err != nil {
			return "", types.E_INVARG
		}
		return result, 0
	} else if strings.HasPrefix(salt, "$5$") {
		// SHA256 - non-wizards cannot use custom rounds
		if !isWizard && strings.HasPrefix(salt, "$5$rounds=") {
			return "", types.E_PERM
		}
		result, err := cryptSHA256(password, salt)
		if err != nil {
			return "", types.E_INVARG
		}
		return result, 0
	} else if strings.HasPrefix(salt, "$1$") {
		// MD5
		result, err := cryptMD5(password, salt)
		if err != nil {
			return "", types.E_INVARG
		}
		return result, 0
	} else if salt == "" || !strings.HasPrefix(salt, "$") {
		// Default to traditional Unix DES crypt
		result, err := cryptDES(password, salt)
		if err != nil {
			return "", types.E_INVARG
		}
		return result, 0
	}
	// A "$tag$..." salt whose tag is not a recognized algorithm is rejected by
	// glibc crypt, which returns the failure marker "*0" (matching Toast).
	if strings.HasPrefix(salt, "$") {
		return "*0", 0
	}
	// Non-"$" salts with characters outside the canonical DES alphabet fall
	// through to traditional crypt, which keeps the original two leading
	// characters in the output (matching Toast).
	result, err := cryptDESUnknownPrefix(password, salt)
	if err != nil {
		return "", types.E_INVARG
	}
	return result, 0
}

// cryptPassword implements crypt with algorithm detection from salt (legacy, no perm check)
// ----------------------------------------------------------------------------
// Standard Unix crypt(3) password hashing: md5crypt ($1$), sha256crypt ($5$),
// sha512crypt ($6$).
//
// These implement the EXACT algorithms that glibc crypt(3) uses, which is what
// ToastStunt delegates to for these schemes (toaststunt/src/crypto.cc:373,
// bf_crypt -> system crypt(string, salt)).  sha256crypt/sha512crypt follow
// Ulrich Drepper's SHA-crypt specification (http://www.akkadia.org/drepper/
// SHA-crypt.txt); md5crypt follows Poul-Henning Kamp's FreeBSD MD5-crypt.
//
// The rounds= parameter is HONORED, with clamping ONLY as the spec defines
// (1000..999999999, default 5000) -- never a silent 1000 cap.  The algorithm
// and the GNU base64 output ordering are ported from the well-known pure-Go
// implementation github.com/GehirnInc/crypt (BSD-licensed), which is verified
// against the published Drepper/glibc known-answer vectors.
// ----------------------------------------------------------------------------

const (
	shaCryptRoundsMin     = 1000
	shaCryptRoundsMax     = 999999999
	shaCryptRoundsDefault = 5000
	shaCryptSaltLenMax    = 16
	md5CryptSaltLenMax    = 8
)

// cryptB64Alphabet is the GNU/crypt base64 alphabet used by md5crypt and
// SHA-crypt (note: starts with "./", differs from standard base64).
const cryptB64Alphabet = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// cryptBase64_24Bit encodes bytes using the crypt-specific base64 variant that
// processes up to 3 bytes at a time in little-endian 6-bit groups, emitting no
// padding.  Matches glibc's b64_from_24bit ordering.
func cryptBase64_24Bit(src []byte) []byte {
	if len(src) == 0 {
		return []byte{}
	}
	dst := make([]byte, (len(src)*8+5)/6)
	di, si := 0, 0
	n := len(src) / 3 * 3
	for si < n {
		val := uint(src[si+2])<<16 | uint(src[si+1])<<8 | uint(src[si])
		dst[di+0] = cryptB64Alphabet[val&0x3f]
		dst[di+1] = cryptB64Alphabet[val>>6&0x3f]
		dst[di+2] = cryptB64Alphabet[val>>12&0x3f]
		dst[di+3] = cryptB64Alphabet[val>>18]
		di += 4
		si += 3
	}
	rem := len(src) - si
	if rem == 0 {
		return dst
	}
	val := uint(src[si+0])
	if rem == 2 {
		val |= uint(src[si+1]) << 8
	}
	dst[di+0] = cryptB64Alphabet[val&0x3f]
	dst[di+1] = cryptB64Alphabet[val>>6&0x3f]
	if rem == 2 {
		dst[di+2] = cryptB64Alphabet[val>>12]
	}
	return dst
}

// cryptRepeatBytes returns a slice of the given length filled by repeating
// input (the "seq" construction from the SHA-crypt spec, steps 16/20).
func cryptRepeatBytes(input []byte, length int) []byte {
	if len(input) == 0 {
		return make([]byte, length)
	}
	out := make([]byte, length)
	for i := 0; i < length; i += len(input) {
		copy(out[i:], input)
	}
	return out
}

// parseCryptSalt parses a "$<id>$[rounds=N$]salt" prefix.  It returns the salt
// (truncated to saltLenMax, terminated at the next '$'), the effective rounds
// (clamped to [shaCryptRoundsMin, shaCryptRoundsMax]), and whether a rounds=
// parameter was explicitly present.  hasRounds controls whether the rounds=
// parameter is recognized (md5crypt has no rounds).
func parseCryptSalt(salt, magic string, hasRounds bool, saltLenMax int) (saltValue string, rounds int, roundsGiven bool) {
	rounds = shaCryptRoundsDefault
	rest := strings.TrimPrefix(salt, magic)
	if hasRounds && strings.HasPrefix(rest, "rounds=") {
		afterEq := rest[len("rounds="):]
		if dollar := strings.IndexByte(afterEq, '$'); dollar >= 0 {
			if n, err := strconv.Atoi(afterEq[:dollar]); err == nil {
				rounds = n
				if rounds < shaCryptRoundsMin {
					rounds = shaCryptRoundsMin
				}
				if rounds > shaCryptRoundsMax {
					rounds = shaCryptRoundsMax
				}
				roundsGiven = true
				rest = afterEq[dollar+1:]
			}
		}
	}
	// Salt ends at the next '$' (the hash separator) if present.
	if dollar := strings.IndexByte(rest, '$'); dollar >= 0 {
		rest = rest[:dollar]
	}
	if len(rest) > saltLenMax {
		rest = rest[:saltLenMax]
	}
	return rest, rounds, roundsGiven
}

// cryptMD5 implements Poul-Henning Kamp's MD5-crypt ($1$), the algorithm used
// by glibc crypt(3) for the "$1$" prefix.
func cryptMD5(password, salt string) (string, error) {
	// A random salt is only synthesized when no salt argument was supplied at
	// all; "$1$$" is a deliberately EMPTY salt (matches glibc crypt(3)).
	if salt == "" {
		salt = "$1$" + generateRandomSalt(md5CryptSaltLenMax)
	}
	saltValue, _, _ := parseCryptSalt(salt, "$1$", false, md5CryptSaltLenMax)
	key := []byte(password)
	saltB := []byte(saltValue)
	keyLen := len(key)

	// Compute sumB = MD5(key || salt || key)
	h := md5.New()
	h.Write(key)
	h.Write(saltB)
	h.Write(key)
	sumB := h.Sum(nil)

	// Compute sumA = MD5(key || "$1$" || salt || repeat(sumB, keyLen) || ...)
	h.Reset()
	h.Write(key)
	h.Write([]byte("$1$"))
	h.Write(saltB)
	h.Write(cryptRepeatBytes(sumB, keyLen))
	for i := keyLen; i > 0; i >>= 1 {
		if i%2 == 0 {
			h.Write(key[0:1])
		} else {
			h.Write([]byte{0})
		}
	}
	sumA := h.Sum(nil)

	// 1000 rounds of strengthening.
	for i := 0; i < 1000; i++ {
		h.Reset()
		if i%2 != 0 {
			h.Write(key)
		} else {
			h.Write(sumA)
		}
		if i%3 != 0 {
			h.Write(saltB)
		}
		if i%7 != 0 {
			h.Write(key)
		}
		if i&1 != 0 {
			h.Write(sumA)
		} else {
			h.Write(key)
		}
		sumA = h.Sum(sumA[:0])
	}

	out := cryptBase64_24Bit([]byte{
		sumA[12], sumA[6], sumA[0],
		sumA[13], sumA[7], sumA[1],
		sumA[14], sumA[8], sumA[2],
		sumA[15], sumA[9], sumA[3],
		sumA[5], sumA[10], sumA[4],
		sumA[11],
	})
	return "$1$" + saltValue + "$" + string(out), nil
}

// cryptSHA256 implements Ulrich Drepper's sha256crypt ($5$), the algorithm used
// by glibc crypt(3) for the "$5$" prefix.  rounds= is honored (clamped only to
// the spec range 1000..999999999, default 5000).
func cryptSHA256(password, salt string) (string, error) {
	if salt == "" {
		salt = "$5$" + generateRandomSalt(shaCryptSaltLenMax)
	}
	saltValue, rounds, roundsGiven := parseCryptSalt(salt, "$5$", true, shaCryptSaltLenMax)
	sumA := shaCryptDigest(sha256.New, []byte(password), []byte(saltValue), rounds)
	ordered := []byte{
		sumA[20], sumA[10], sumA[0],
		sumA[11], sumA[1], sumA[21],
		sumA[2], sumA[22], sumA[12],
		sumA[23], sumA[13], sumA[3],
		sumA[14], sumA[4], sumA[24],
		sumA[5], sumA[25], sumA[15],
		sumA[26], sumA[16], sumA[6],
		sumA[17], sumA[7], sumA[27],
		sumA[8], sumA[28], sumA[18],
		sumA[29], sumA[19], sumA[9],
		sumA[30], sumA[31],
	}
	return shaCryptOutput("$5$", saltValue, rounds, roundsGiven, ordered), nil
}

// cryptSHA512 implements Ulrich Drepper's sha512crypt ($6$), the algorithm used
// by glibc crypt(3) for the "$6$" prefix.  rounds= is honored (clamped only to
// the spec range 1000..999999999, default 5000).
func cryptSHA512(password, salt string) (string, error) {
	if salt == "" {
		salt = "$6$" + generateRandomSalt(shaCryptSaltLenMax)
	}
	saltValue, rounds, roundsGiven := parseCryptSalt(salt, "$6$", true, shaCryptSaltLenMax)
	sumA := shaCryptDigest(sha512.New, []byte(password), []byte(saltValue), rounds)
	ordered := []byte{
		sumA[42], sumA[21], sumA[0],
		sumA[1], sumA[43], sumA[22],
		sumA[23], sumA[2], sumA[44],
		sumA[45], sumA[24], sumA[3],
		sumA[4], sumA[46], sumA[25],
		sumA[26], sumA[5], sumA[47],
		sumA[48], sumA[27], sumA[6],
		sumA[7], sumA[49], sumA[28],
		sumA[29], sumA[8], sumA[50],
		sumA[51], sumA[30], sumA[9],
		sumA[10], sumA[52], sumA[31],
		sumA[32], sumA[11], sumA[53],
		sumA[54], sumA[33], sumA[12],
		sumA[13], sumA[55], sumA[34],
		sumA[35], sumA[14], sumA[56],
		sumA[57], sumA[36], sumA[15],
		sumA[16], sumA[58], sumA[37],
		sumA[38], sumA[17], sumA[59],
		sumA[60], sumA[39], sumA[18],
		sumA[19], sumA[61], sumA[40],
		sumA[41], sumA[20], sumA[62],
		sumA[63],
	}
	return shaCryptOutput("$6$", saltValue, rounds, roundsGiven, ordered), nil
}

// shaCryptOutput assembles the final "$id$[rounds=N$]salt$hash" string.  The
// "rounds=" segment is emitted only when the caller explicitly requested rounds
// (matching glibc, which omits it for the default).
func shaCryptOutput(magic, saltValue string, rounds int, roundsGiven bool, ordered []byte) string {
	var b strings.Builder
	b.WriteString(magic)
	if roundsGiven {
		b.WriteString("rounds=")
		b.WriteString(strconv.Itoa(rounds))
		b.WriteByte('$')
	}
	b.WriteString(saltValue)
	b.WriteByte('$')
	b.Write(cryptBase64_24Bit(ordered))
	return b.String()
}

// shaCryptDigest runs the Drepper SHA-crypt key derivation for the given hash
// constructor (sha256.New or sha512.New) and returns the raw digest bytes
// (before the algorithm-specific output permutation).
func shaCryptDigest(newHash func() hash.Hash, key, saltB []byte, rounds int) []byte {
	keyLen := len(key)
	saltLen := len(saltB)
	h := newHash()

	// sumB = H(key || salt || key)  (steps 4-8)
	h.Write(key)
	h.Write(saltB)
	h.Write(key)
	sumB := h.Sum(nil)

	// sumA  (steps 1-3, 9-12)
	h.Reset()
	h.Write(key)
	h.Write(saltB)
	h.Write(cryptRepeatBytes(sumB, keyLen))
	for i := keyLen; i > 0; i >>= 1 {
		if i%2 == 0 {
			h.Write(key)
		} else {
			h.Write(sumB)
		}
	}
	sumA := h.Sum(nil)

	// seqP  (steps 13-16): repeat(H(key * keyLen), keyLen)
	h.Reset()
	for i := 0; i < keyLen; i++ {
		h.Write(key)
	}
	seqP := cryptRepeatBytes(h.Sum(nil), keyLen)

	// seqS  (steps 17-20): repeat(H(salt * (16 + sumA[0])), saltLen)
	h.Reset()
	for i := 0; i < 16+int(sumA[0]); i++ {
		h.Write(saltB)
	}
	seqS := cryptRepeatBytes(h.Sum(nil), saltLen)

	// Step 21: the strengthening loop, honoring the requested round count.
	for i := 0; i < rounds; i++ {
		h.Reset()
		if i&1 != 0 {
			h.Write(seqP)
		} else {
			h.Write(sumA)
		}
		if i%3 != 0 {
			h.Write(seqS)
		}
		if i%7 != 0 {
			h.Write(seqP)
		}
		if i&1 != 0 {
			h.Write(sumA)
		} else {
			h.Write(seqP)
		}
		sumA = h.Sum(sumA[:0])
	}
	return sumA
}

func parseBcryptPrefixCost(salt string) (int, error) {
	separator := strings.IndexByte(salt[4:], '$')
	if separator < 0 {
		return 0, nil
	}
	separator += 4
	if len(salt) < 7 || separator == 4 {
		return 0, fmt.Errorf("invalid bcrypt cost")
	}
	costToken := salt[4:separator]
	for _, digit := range costToken {
		if digit < '0' || digit > '9' {
			return 0, fmt.Errorf("invalid bcrypt cost")
		}
	}
	cost, err := strconv.Atoi(costToken)
	if err != nil {
		return 0, fmt.Errorf("invalid bcrypt cost")
	}
	if cost < 4 || cost > 31 {
		return 0, fmt.Errorf("invalid bcrypt cost: must be 4-31")
	}
	return cost, nil
}

func parseBcryptCost(salt string) (int, error) {
	if len(salt) < 7 || salt[4] < '0' || salt[4] > '9' ||
		salt[5] < '0' || salt[5] > '9' || salt[6] != '$' {
		return 0, fmt.Errorf("invalid bcrypt cost: expected exactly two digits")
	}
	cost := int(salt[4]-'0')*10 + int(salt[5]-'0')
	if cost < 4 || cost > 31 {
		return 0, fmt.Errorf("invalid bcrypt cost: must be 4-31")
	}
	return cost, nil
}

// cryptBcrypt implements bcrypt ($2a$, $2x$, $2y$)
func cryptBcrypt(password, salt string) (string, error) {
	// bcrypt format: $2a$NN$<salt>
	// Salt can be either 16 raw bytes or 22 base64-encoded chars
	if len(salt) < 7 {
		return "", fmt.Errorf("invalid bcrypt salt: too short")
	}
	prefix := salt[:4]

	cost, err := parseBcryptCost(salt)
	if err != nil {
		return "", err
	}

	// Salt portion - can be 16 raw bytes or 22 base64 chars
	saltPortion := salt[7:]
	var saltEncoded string
	if len(saltPortion) == 16 {
		// Raw 16 bytes - encode to 22 base64 chars
		saltEncoded = bcryptBase64Encode([]byte(saltPortion))
	} else if len(saltPortion) >= 22 {
		// Already encoded
		saltEncoded = saltPortion[:22]
	} else {
		return "", fmt.Errorf("invalid bcrypt salt: salt must be 16 or 22 characters")
	}

	rawSalt, err := cryptbcrypt.Base64Decode([]byte(saltEncoded))
	if err != nil || len(rawSalt) != 16 {
		return "", fmt.Errorf("invalid bcrypt salt")
	}

	key := []byte(password)
	if prefix == "$2x$" {
		key = bcrypt2xSchedule(key)
	}
	hash, err := cryptbcrypt.GenerateFromPasswordSalt(key, rawSalt, cost)
	if err != nil {
		return "", err
	}

	hashStr := string(hash)
	// GenerateFromPasswordSalt emits $2a$. The 2y corrected variant differs
	// only in its marker; 2x uses the historical schedule synthesized above.
	if (prefix == "$2x$" || prefix == "$2y$") && strings.HasPrefix(hashStr, "$2a$") {
		hashStr = prefix + hashStr[4:]
	}
	return hashStr, nil
}

// cryptDES implements traditional Unix DES crypt
// Produces a 13-character result: 2-char salt + 11-char hash
// On Unix: uses system crypt(3) for compatibility with ToastStunt
// On Windows: returns error (matches ToastStunt behavior)
func cryptDES(password, salt string) (string, error) {
	const alphabet = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

	// Generate or validate salt (first 2 characters)
	var saltChars string
	if len(salt) >= 2 {
		saltChars = salt[:2]
	} else {
		// Generate random 2-character salt
		saltBytes := make([]byte, 2)
		rand.Read(saltBytes)
		saltChars = string([]byte{alphabet[int(saltBytes[0])%64], alphabet[int(saltBytes[1])%64]})
	}

	// Use platform-specific implementation
	// On Unix: calls system crypt(3)
	// On Windows: returns error
	return cryptDESPlatform(password, saltChars)
}

// cryptDESUnknownPrefix handles crypt fallback for unknown "$"-prefixed salts.
// Compatibility behavior keeps the original two salt characters in output while
// normalizing them for hashing.
func cryptDESUnknownPrefix(password, salt string) (string, error) {
	if len(salt) < 2 {
		return cryptDES(password, salt)
	}
	original := salt[:2]
	normalized := string([]byte{
		normalizeDESSaltChar(original[0]),
		normalizeDESSaltChar(original[1]),
	})
	hash, err := cryptDESPlatform(password, normalized)
	if err != nil {
		return "", err
	}
	if len(hash) >= 2 {
		hash = original + hash[2:]
	}
	return hash, nil
}

func normalizeDESSaltChar(c byte) byte {
	const alphabet = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	if strings.ContainsRune(alphabet, rune(c)) {
		return c
	}
	// Legacy mapping used by old crypt implementations for out-of-alphabet bytes.
	idx := (int(c) - int('.')) & 0x3f
	return alphabet[idx]
}

// extractSalt extracts the salt value from a crypt-style salt string
// generateRandomSalt creates a random salt string
func generateRandomSalt(length int) string {
	const chars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789./"
	bytes := make([]byte, length)
	rand.Read(bytes)
	for i := range bytes {
		bytes[i] = chars[int(bytes[i])%len(chars)]
	}
	return string(bytes)
}

// base64Encode encodes bytes to a crypt-style base64 string
// ============================================================================
// HASHING BUILTINS
// ============================================================================

type hashAlgorithm uint8

const (
	hashUnknown hashAlgorithm = iota
	hashMD5
	hashSHA1
	hashSHA224
	hashSHA256
	hashSHA384
	hashSHA512
	hashRIPEMD160
)

func parseHashAlgorithm(name string) hashAlgorithm {
	// Keep the old lowercase matching behavior: Unicode folding would also
	// accept a long s in place of an ASCII s without the byte-length check.
	switch {
	case len(name) == 6 && strings.EqualFold(name, "sha256"):
		return hashSHA256
	case strings.EqualFold(name, "md5"):
		return hashMD5
	case len(name) == 4 && strings.EqualFold(name, "sha1"):
		return hashSHA1
	case len(name) == 6 && strings.EqualFold(name, "sha224"):
		return hashSHA224
	case len(name) == 6 && strings.EqualFold(name, "sha384"):
		return hashSHA384
	case len(name) == 6 && strings.EqualFold(name, "sha512"):
		return hashSHA512
	case strings.EqualFold(name, "ripemd160"):
		return hashRIPEMD160
	default:
		return hashUnknown
	}
}

func (algo hashAlgorithm) digest(data []byte, binaryOutput bool) types.Result {
	switch algo {
	case hashMD5:
		sum := md5.Sum(data)
		return formatDigest(sum[:], binaryOutput)
	case hashSHA1:
		sum := sha1.Sum(data)
		return formatDigest(sum[:], binaryOutput)
	case hashSHA224:
		sum := sha256.Sum224(data)
		return formatDigest(sum[:], binaryOutput)
	case hashSHA256:
		sum := sha256.Sum256(data)
		return formatDigest(sum[:], binaryOutput)
	case hashSHA384:
		sum := sha512.Sum384(data)
		return formatDigest(sum[:], binaryOutput)
	case hashSHA512:
		sum := sha512.Sum512(data)
		return formatDigest(sum[:], binaryOutput)
	case hashRIPEMD160:
		h := ripemd160.New()
		h.Write(data)
		var sum [ripemd160.Size]byte
		return formatDigest(h.Sum(sum[:0]), binaryOutput)
	default:
		return types.Err(types.E_INVARG)
	}
}

// builtinStringHash hashes a string with specified algorithm
// string_hash(str [, algo [, binary]]) -> str
func builtinStringHash(ctx *Execution, args []types.Value) types.Result {
	str := args[0]
	ok := str.Type() == types.TYPE_STR
	if !ok {
		return types.Err(types.E_TYPE)
	}

	algo := "sha256"
	if len(args) >= 2 {
		algoVal := args[1]
		ok := algoVal.Type() == types.TYPE_STR
		if !ok {
			return types.Err(types.E_TYPE)
		}
		algo = algoVal.Str()
	}
	binaryOutput := false
	if len(args) >= 3 {
		binaryOutput = args[2].Truthy()
	}

	var scratch [256]byte
	return parseHashAlgorithm(algo).digest(append(scratch[:0], str.Str()...), binaryOutput)
}

// builtinBinaryHash hashes a binary string with specified algorithm
// binary_hash(str [, algo [, binary]]) -> str
func builtinBinaryHash(ctx *Execution, args []types.Value) types.Result {
	str := args[0]
	ok := str.Type() == types.TYPE_STR
	if !ok {
		return types.Err(types.E_TYPE)
	}

	algo := "sha256"
	if len(args) >= 2 {
		algoVal := args[1]
		ok := algoVal.Type() == types.TYPE_STR
		if !ok {
			return types.Err(types.E_TYPE)
		}
		algo = algoVal.Str()
	}

	binaryOutput := false
	if len(args) >= 3 {
		binaryOutput = args[2].Truthy()
	}

	// Decode binary string
	var scratch [64]byte
	bytes, hasErr := appendDecodedBinary(scratch[:0], str.Str())
	if hasErr {
		return types.Err(types.E_INVARG)
	}

	return parseHashAlgorithm(algo).digest(bytes, binaryOutput)
}

// builtinValueHash hashes any MOO value with specified algorithm
// value_hash(val [, algo [, binary]]) -> str
func builtinValueHash(ctx *Execution, args []types.Value) types.Result {
	algo := "sha256"
	if len(args) >= 2 {
		algoVal := args[1]
		ok := algoVal.Type() == types.TYPE_STR
		if !ok {
			return types.Err(types.E_TYPE)
		}
		algo = algoVal.Str()
	}

	binaryOutput := false
	if len(args) >= 3 {
		binaryOutput = args[2].Truthy()
	}

	literal := taskLiteral(ctx, args[0], ctx.Session.maxStringConcatFor(ctx.Context))
	if !literal.IsNormal() {
		return literal
	}
	return parseHashAlgorithm(algo).digest([]byte(literal.Val.Str()), binaryOutput)
}

// ============================================================================
// HMAC BUILTINS
// ============================================================================

// builtinStringHmac computes HMAC for a string
// string_hmac(str, key [, algo [, binary]]) -> str
func builtinStringHmac(ctx *Execution, args []types.Value) types.Result {
	str := args[0]
	ok := str.Type() == types.TYPE_STR
	if !ok {
		return types.Err(types.E_TYPE)
	}

	keyVal := args[1]
	if keyVal.Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}

	// Decode key as binary string
	var keyScratch [hmacBlockSize]byte
	key, hasErr := appendDecodedBinary(keyScratch[:0], keyVal.Str())
	if hasErr {
		return types.Err(types.E_INVARG)
	}

	algo := "sha256"
	if len(args) >= 3 {
		algoVal := args[2]
		ok := algoVal.Type() == types.TYPE_STR
		if !ok {
			return types.Err(types.E_TYPE)
		}
		algo = algoVal.Str()
	}
	binaryOutput := false
	if len(args) >= 4 {
		binaryOutput = args[3].Truthy()
	}

	return hmacDigest(parseHashAlgorithm(algo), key, str.Str(), binaryOutput)
}

// builtinBinaryHmac computes HMAC for a binary string
// binary_hmac(str, key [, algo [, binary]]) -> str
func builtinBinaryHmac(ctx *Execution, args []types.Value) types.Result {
	str := args[0]
	ok := str.Type() == types.TYPE_STR
	if !ok {
		return types.Err(types.E_TYPE)
	}

	keyVal := args[1]
	if keyVal.Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}

	// Decode both as binary strings
	var dataScratch [hmacInlineData]byte
	data, hasErr := appendDecodedBinary(dataScratch[:0], str.Str())
	if hasErr {
		return types.Err(types.E_INVARG)
	}

	var keyScratch [hmacBlockSize]byte
	key, hasErr := appendDecodedBinary(keyScratch[:0], keyVal.Str())
	if hasErr {
		return types.Err(types.E_INVARG)
	}

	algo := "sha256"
	if len(args) >= 3 {
		algoVal := args[2]
		ok := algoVal.Type() == types.TYPE_STR
		if !ok {
			return types.Err(types.E_TYPE)
		}
		algo = algoVal.Str()
	}

	binaryOutput := false
	if len(args) >= 4 {
		binaryOutput = args[3].Truthy()
	}

	return hmacDigest(parseHashAlgorithm(algo), key, data, binaryOutput)
}

// builtinValueHmac computes HMAC for any MOO value
// value_hmac(val, key [, algo [, binary]]) -> str
func builtinValueHmac(ctx *Execution, args []types.Value) types.Result {
	keyVal := args[1]
	if keyVal.Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}

	algo := "sha256"
	if len(args) >= 3 {
		algoVal := args[2]
		ok := algoVal.Type() == types.TYPE_STR
		if !ok {
			return types.Err(types.E_TYPE)
		}
		algo = algoVal.Str()
	}

	binaryOutput := false
	if len(args) >= 4 {
		binaryOutput = args[3].Truthy()
	}

	literal := taskLiteral(ctx, args[0], ctx.Session.maxStringConcatFor(ctx.Context))
	if !literal.IsNormal() {
		return literal
	}
	var keyScratch [hmacBlockSize]byte
	key, hasErr := appendDecodedBinary(keyScratch[:0], keyVal.Str())
	if hasErr {
		return types.Err(types.E_INVARG)
	}

	return hmacDigest(parseHashAlgorithm(algo), key, literal.Val.Str(), binaryOutput)
}

// SHA-1 and SHA-256, the two HMAC algorithms, both use 64-byte blocks.
const hmacBlockSize = 64

// Messages up to this size are hashed from a stack buffer holding the inner
// pad and the message, so a short HMAC allocates only its result string.
const hmacInlineData = 256

// hmacDigest computes the RFC 2104 HMAC of data, as OpenSSL's HMAC() does
// for Toast: H((K ^ opad) || H((K ^ ipad) || data)). The inner pad and a
// message up to hmacInlineData bytes share a stack buffer, so a short HMAC
// allocates only its result string.
func hmacDigest[T string | []byte](algo hashAlgorithm, key []byte, data T, binaryOutput bool) types.Result {
	if algo != hashSHA1 && algo != hashSHA256 {
		return types.Err(types.E_INVARG)
	}
	var block [hmacBlockSize]byte
	if len(key) > hmacBlockSize {
		if algo == hashSHA1 {
			sum := sha1.Sum(key)
			copy(block[:], sum[:])
		} else {
			sum := sha256.Sum256(key)
			copy(block[:], sum[:])
		}
	} else {
		copy(block[:], key)
	}
	var stack [hmacBlockSize + hmacInlineData]byte
	inner := stack[:hmacBlockSize]
	if len(data) > hmacInlineData {
		inner = make([]byte, hmacBlockSize, hmacBlockSize+len(data))
	}
	for i, b := range block {
		inner[i] = b ^ 0x36
	}
	inner = append(inner, data...)
	var outer [hmacBlockSize + sha256.Size]byte
	for i, b := range block {
		outer[i] = b ^ 0x5c
	}
	if algo == hashSHA1 {
		sum := sha1.Sum(inner)
		copy(outer[hmacBlockSize:], sum[:])
		sum = sha1.Sum(outer[:hmacBlockSize+sha1.Size])
		return formatDigest(sum[:], binaryOutput)
	}
	sum := sha256.Sum256(inner)
	copy(outer[hmacBlockSize:], sum[:])
	sum = sha256.Sum256(outer[:])
	return formatDigest(sum[:], binaryOutput)
}

// ============================================================================
// SALT AND RANDOM BUILTINS
// ============================================================================

// builtinSalt generates a salt string for crypt
// salt(prefix, random_data) -> str
func builtinSalt(ctx *Execution, args []types.Value) types.Result {
	prefix := args[0]
	if prefix.Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}

	randomVal := args[1]
	if randomVal.Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}

	// Decode the random data as binary string
	var randomScratch [64]byte
	randomBytes, hasErr := appendDecodedBinary(randomScratch[:0], randomVal.Str())
	if hasErr {
		return types.Err(types.E_INVARG)
	}

	prefixStr := prefix.Str()
	var result string

	switch {
	case !strings.HasPrefix(prefixStr, "$"):
		// Unrecognized prefixes fall back to a traditional two-character DES
		// salt, just like Toast's salt() implementation.
		if len(randomBytes) < 2 {
			return types.Err(types.E_INVARG)
		}
		const alphabet = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
		result = string([]byte{alphabet[randomBytes[0]&0x3f], alphabet[randomBytes[1]&0x3f]})

	case strings.HasPrefix(prefixStr, "$1$"):
		// MD5 crypt - needs at least 3 bytes for 6 chars
		if len(randomBytes) < 6 {
			return types.Err(types.E_INVARG)
		}
		var out [3 + 8]byte
		result = string(appendCryptSalt(append(out[:0], "$1$"...), randomBytes, 8))

	case strings.HasPrefix(prefixStr, "$5$") || strings.HasPrefix(prefixStr, "$6$"):
		// SHA256/SHA512 - needs at least 3 bytes
		if len(randomBytes) < 3 {
			return types.Err(types.E_INVARG)
		}
		// Check for rounds specification
		roundsPrefix := ""
		if strings.Contains(prefixStr, "rounds=") {
			// Parse and validate rounds
			parts := strings.SplitN(prefixStr, "$", 4)
			if len(parts) >= 3 {
				var rounds int
				after, found := strings.CutPrefix(parts[2], "rounds=")
				if found {
					roundsStr := strings.TrimSuffix(after, "$")
					n := 0
					for _, c := range roundsStr {
						if c >= '0' && c <= '9' {
							n = n*10 + int(c-'0')
						}
					}
					rounds = n
					if rounds < 1000 || rounds > 999999999 {
						return types.Err(types.E_INVARG)
					}
					roundsPrefix = "rounds=" + roundsStr + "$"
				}
			}
		}
		salt := cryptSaltEncode(randomBytes, 16)
		if strings.HasPrefix(prefixStr, "$5$") {
			result = "$5$" + roundsPrefix + salt
		} else {
			result = "$6$" + roundsPrefix + salt
		}

	case strings.HasPrefix(prefixStr, "$2a$") || strings.HasPrefix(prefixStr, "$2y$"):
		// bcrypt - needs 16 bytes
		if len(randomBytes) < 16 {
			return types.Err(types.E_INVARG)
		}
		// Get cost factor
		costStr := "05"
		if len(prefixStr) > 4 {
			parts := strings.SplitN(prefixStr, "$", 4)
			if len(parts) >= 3 {
				costToken := parts[2]
				if len(costToken) < 2 {
					return types.Err(types.E_INVARG)
				}
				for _, c := range costToken {
					if c < '0' || c > '9' {
						return types.Err(types.E_INVARG)
					}
				}
				cost, err := strconv.Atoi(costToken)
				if err != nil {
					return types.Err(types.E_INVARG)
				}
				if cost < 4 || cost > 31 {
					return types.Err(types.E_INVARG)
				}
				costStr = fmt.Sprintf("%02d", cost)
			}
		}
		// Encode using bcrypt's radix64 encoding
		salt := bcryptBase64Encode(randomBytes[:16])
		result = prefixStr[:4] + costStr + "$" + salt

	default:
		return types.Err(types.E_INVARG)
	}

	return types.Ok(types.NewStr(result))
}

func cryptSaltEncode(data []byte, length int) string {
	return string(appendCryptSalt(make([]byte, 0, length), data, length))
}

// appendCryptSalt appends at most length crypt-alphabet characters encoding
// data, six bits at a time from the low end.
func appendCryptSalt(dst, data []byte, length int) []byte {
	const alphabet = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	start := len(dst)
	var bits uint64
	available := 0
	for _, b := range data {
		bits |= uint64(b) << available
		available += 8
		for available >= 6 && len(dst)-start < length {
			dst = append(dst, alphabet[bits&0x3f])
			bits >>= 6
			available -= 6
		}
	}
	if available > 0 && len(dst)-start < length {
		dst = append(dst, alphabet[bits&0x3f])
	}
	return dst
}

// builtinRandomBytes generates random bytes
// random_bytes(count) -> str (binary encoded)
func builtinRandomBytes(ctx *Execution, args []types.Value) types.Result {
	countVal := args[0]
	ok := countVal.Type() == types.TYPE_INT
	if !ok {
		return types.Err(types.E_TYPE)
	}

	count := int(countVal.Int())
	if count < 0 || count > 10000 {
		return types.Err(types.E_INVARG)
	}

	// Check string length limit before generating bytes (update from load_server_options cache first)
	// The encoded string will be longer than count due to ~XX escapes
	// but checking count first prevents unnecessary work
	ctx.Session.UpdateContextLimits(ctx.Context)
	if ctx.CheckStringLimit(count) != types.E_NONE {
		return ctx.spaceResult()
	}

	bytes := make([]byte, count)
	_, err := rand.Read(bytes)
	if err != nil {
		return types.Err(types.E_INVARG)
	}

	resultStr := EncodeRawToBinary(bytes)

	// Check actual encoded length (may be longer due to escapes)
	if ctx.CheckStringLimit(len(resultStr)) != types.E_NONE {
		return ctx.spaceResult()
	}

	return types.Ok(types.NewStr(resultStr))
}

// Toast exempts digest output from max_string_concat in both output formats.
func formatDigest(data []byte, binaryOutput bool) types.Result {
	var scratch [3 * sha512.Size]byte
	if binaryOutput {
		n := 0
		for _, b := range data {
			scratch[n], scratch[n+1], scratch[n+2] = '~', hexDigits[b>>4], hexDigits[b&0xF]
			n += 3
		}
		return types.Ok(types.NewStr(string(scratch[:n])))
	}
	out := scratch[:2*len(data)]
	for i, b := range data {
		binary.LittleEndian.PutUint16(out[2*i:], hexPairs[b])
	}
	return types.Ok(types.NewStr(string(out)))
}

// hexPairs holds the two uppercase hex digits of each byte value, first
// digit in the low byte, so formatDigest writes both with one store.
var hexPairs = func() (pairs [256]uint16) {
	for i := range pairs {
		pairs[i] = uint16(hexDigits[i>>4]) | uint16(hexDigits[i&0xF])<<8
	}
	return pairs
}()

// bcryptBase64Encode encodes 16 bytes to 22 characters using bcrypt's radix64 alphabet
// bcrypt uses a non-standard base64 alphabet: ./ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789
func bcryptBase64Encode(data []byte) string {
	const bcryptChars = "./ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	if len(data) < 16 {
		return ""
	}

	// 16 bytes = 128 bits -> 22 base64 characters (132 bits, 4 padding bits)
	result := make([]byte, 22)
	idx := 0

	// Process 5 groups of 3 bytes each (15 bytes = 20 chars)
	for i := 0; i < 15; i += 3 {
		b1, b2, b3 := data[i], data[i+1], data[i+2]
		// Pack 3 bytes into 4 6-bit values
		result[idx] = bcryptChars[(b1>>2)&0x3f]
		result[idx+1] = bcryptChars[((b1<<4)|(b2>>4))&0x3f]
		result[idx+2] = bcryptChars[((b2<<2)|(b3>>6))&0x3f]
		result[idx+3] = bcryptChars[b3&0x3f]
		idx += 4
	}

	// Process the last byte (1 byte = 2 chars)
	b := data[15]
	result[idx] = bcryptChars[(b>>2)&0x3f]
	result[idx+1] = bcryptChars[(b<<4)&0x3f]

	return string(result)
}

func cryptoDescriptors() []Descriptor {
	return []Descriptor{
		function("encode_base64", Ambient, builtinEncodeBase64, 1, 2, 2, -1).repeatable(),
		function("decode_base64", Ambient, builtinDecodeBase64, 1, 2, 2, -1).repeatable(),
		function("encode_binary", Ambient, builtinEncodeBinary, 0, -1).repeatable(),
		function("decode_binary", Ambient, builtinDecodeBinary, 1, 2, 2, -1).repeatable(),
		function("crypt", Ambient, builtinCrypt, 1, 2, 2, 2),
		function("string_hash", Pure, builtinStringHash, 1, 3, 2, 2, -1),
		function("binary_hash", Pure, builtinBinaryHash, 1, 3, 2, 2, -1),
		function("value_hash", Ambient, builtinValueHash, 1, 3, -1, 2, -1),
		function("string_hmac", Pure, builtinStringHmac, 2, 4, 2, 2, 2, -1),
		function("binary_hmac", Pure, builtinBinaryHmac, 2, 4, 2, 2, 2, -1),
		function("value_hmac", Ambient, builtinValueHmac, 2, 4, -1, 2, 2, -1),
		function("salt", Pure, builtinSalt, 2, 2, 2, 2),
		function("random_bytes", Ambient, builtinRandomBytes, 1, 1, 0),
	}
}
