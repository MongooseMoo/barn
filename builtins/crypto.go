package builtins

import (
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/MongooseMoo/barn/types"

	cryptbcrypt "github.com/go-crypt/x/bcrypt"
	cryptkdf "github.com/go-crypt/x/crypt"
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

	var scratch [64]byte
	var bytes []byte
	raw := str.Str()
	if !fullyNumeric || strings.IndexByte(raw, '~') >= 0 {
		var hasErr bool
		bytes, hasErr = appendDecodedBinary(scratch[:0], raw)
		if hasErr {
			return types.Err(types.E_INVARG)
		}
	}

	if fullyNumeric {
		var result types.Value
		if bytes == nil {
			result = types.NewByteList(raw)
		} else {
			result = types.NewByteList(bytes)
		}
		// Check size limit
		if ctx.Session.CheckListLimitForTask(ctx.Context, result) != types.E_NONE {
			return ctx.spaceResult()
		}
		return types.Ok(result)
	}

	// Group printable ASCII and horizontal tabs as strings. Toast keeps tab in
	// the surrounding string run even though the other control bytes are ints.
	// Count the elements first so the list is one exact allocation, and
	// slice every run from one copy of the decoded bytes.
	count, inRun := 0, false
	for _, b := range bytes {
		if b == '\t' || (b >= 32 && b <= 126) {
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
		if b == '\t' || (b >= 32 && b <= 126) {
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

// decodeBinaryString decodes a ~XX encoded string
func decodeBinaryString(s string) ([]byte, bool) {
	return appendDecodedBinary(nil, s)
}

// decodeDigestInput decodes an argument of the binary hash and HMAC builtins.
// Toast decodes it into a stream bounded by max_string_concat, so a bad escape
// counts only when it comes before the limit is passed.
func decodeDigestInput(ctx *Execution, scratch []byte, s string) ([]byte, types.Result) {
	decoded, invalid := appendDecodedBinary(scratch, s)
	if ctx.Session.CheckStringLengthForTask(ctx.Context, len(decoded)) != types.E_NONE {
		return nil, ctx.spaceResult()
	}
	if invalid {
		return nil, types.Err(types.E_INVARG)
	}
	return decoded, types.Result{}
}

// appendDecodedBinary appends the bytes of s to result. On a bad escape it
// returns the bytes before it and true.
func appendDecodedBinary(result []byte, s string) ([]byte, bool) {
	for {
		escape := strings.IndexByte(s, '~')
		if escape < 0 {
			return append(result, s...), false
		}
		if len(s)-escape < 3 {
			return append(result, s[:escape]...), true
		}
		hi := hexValue(s[escape+1])
		lo := hexValue(s[escape+2])
		if hi < 0 || lo < 0 {
			return append(result, s[:escape]...), true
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

// parseCryptPrefix mirrors Toast's parse_prefix (crypto.cc), which salt() and
// crypt() share. method is the "$1$", "$5$", "$6$", "$2a$", "$2x$" or "$2y$"
// prefix, or "" for a prefix Toast does not interpret. count is the explicit
// strength, 0 when none was given.
func parseCryptPrefix(prefix string) (method string, count int, ok bool) {
	if len(prefix) >= 3 && (prefix[1] == '1' || prefix[1] == '5' || prefix[1] == '6') {
		method = prefix[:3]
		if method[0] != '$' || method[2] != '$' {
			return "", 0, false
		}
		end := strings.LastIndexByte(prefix, '$')
		if method == "$1$" || end == 2 {
			return method, 0, true
		}
		digits, found := strings.CutPrefix(prefix[3:end], "rounds=")
		count, ok = parseCryptCount(digits, shaCryptRoundsMin, shaCryptRoundsMax)
		return method, count, found && ok
	}
	if len(prefix) >= 4 && isToastBcryptMethod(prefix[:4]) {
		method = prefix[:4]
		end := strings.LastIndexByte(prefix, '$')
		if end == 3 {
			return method, 0, true
		}
		count, ok = parseCryptCount(prefix[4:end], 4, 31)
		return method, count, len(prefix) >= 7 && ok
	}
	return "", 0, true
}

// isToastBcryptMethod reports the bcrypt prefixes Toast hashes itself. It
// leaves "$2b$" to the system's crypt().
func isToastBcryptMethod(method string) bool {
	return method == "$2a$" || method == "$2x$" || method == "$2y$"
}

// parseCryptCount reads all of s as C's strtol does, allowing leading space
// and a sign, and checks the range.
func parseCryptCount(s string, minimum, maximum int64) (int, bool) {
	n, err := strconv.ParseInt(strings.TrimLeft(s, " \t\n\v\f\r"), 10, 64)
	if err != nil || n < minimum || n > maximum {
		return 0, false
	}
	return int(n), true
}

// builtinCrypt hashes a password.
// crypt(str [, salt]) -> str
// The salt selects the method: two characters for DES, or one of the prefixes
// $1$, $5$, $6$, $sha1$, $2a$, $2b$, $2x$ and $2y$.
func builtinCrypt(ctx *Execution, args []types.Value) types.Result {
	if args[0].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	password := args[0].Str()

	salt := ""
	if len(args) == 2 {
		if args[1].Type() != types.TYPE_STR {
			return types.Err(types.E_TYPE)
		}
		salt = args[1].Str()
	}
	if len(salt) < 2 {
		salt = randomDESSalt()
	}

	method, count, ok := parseCryptPrefix(salt)
	if !ok {
		return types.Raise(types.NewErr(types.E_INVARG), "Invalid salt", types.NewStr(salt))
	}
	bcrypt := isToastBcryptMethod(method)
	if !ctx.IsWizard() && ((bcrypt && count != 5) || (!bcrypt && count != 0)) {
		return types.Raise(types.NewErr(types.E_PERM), "Cannot specify non-default strength", types.NewInt(int64(count)))
	}

	bcryptCost, rounds, hash := planCrypt(password, salt, bcrypt)
	if hash == nil {
		if bcrypt {
			return types.Err(types.E_INVARG)
		}
		return types.Ok(types.NewStr(cryptFailureToken(salt)))
	}

	maxBcryptCost, maxSHARounds := ctx.Session.GetCryptWorkLimits()
	if pending := pendingServerOptions(ctx.Context); pending != nil {
		maxBcryptCost = pending.MaxCryptBcryptCost
		maxSHARounds = pending.MaxCryptSHARounds
	}
	if bcryptCost > maxBcryptCost || rounds > maxSHARounds {
		return types.Err(types.E_QUOTA)
	}
	// Charge work before starting it. One tick represents 1,000 SHA rounds or
	// one bcrypt cost-4 work unit, so expensive hashes participate in the
	// task's existing tick budget instead of hiding behind a single opcode.
	workTicks := int64((rounds + 999) / 1000)
	if bcryptCost >= 4 {
		workTicks = int64(1) << (bcryptCost - 4)
	}
	if !ctx.ChargeBuiltinTicks(workTicks) {
		return types.Err(types.E_QUOTA)
	}

	result, err := hash(password, salt)
	if err != nil {
		return types.Err(types.E_INVARG)
	}
	return types.Ok(types.NewStr(result))
}

// cryptMaxPassword is libxcrypt's CRYPT_MAX_PASSPHRASE_SIZE: its crypt()
// refuses a password this long or longer.
const cryptMaxPassword = 512

// planCrypt checks salt completely and returns the work its hash costs and the
// function that computes it, or a nil function when the method refuses the
// password or salt or Barn has no implementation of it. toastBcrypt marks the
// methods Toast hashes itself, without the checks of the system's crypt().
func planCrypt(password, salt string, toastBcrypt bool) (bcryptCost, rounds int, hash func(password, salt string) (string, error)) {
	if !toastBcrypt && (len(password) >= cryptMaxPassword || hasBadCryptSaltChar(salt)) {
		return 0, 0, nil
	}
	switch {
	case toastBcrypt || strings.HasPrefix(salt, "$2b$"):
		cost, _, err := parseBcryptSalt(salt)
		if err != nil {
			return 0, 0, nil
		}
		return cost, 0, cryptBcrypt
	case strings.HasPrefix(salt, "$5$"), strings.HasPrefix(salt, "$6$"):
		_, rounds, _, err := parseSHACryptSalt(salt)
		if err != nil {
			return 0, 0, nil
		}
		if salt[1] == '5' {
			return 0, rounds, cryptSHA256
		}
		return 0, rounds, cryptSHA512
	case strings.HasPrefix(salt, "$sha1$"):
		_, rounds, err := parseSHA1CryptSalt(salt)
		if err != nil {
			return 0, 0, nil
		}
		return 0, rounds, cryptSHA1
	case strings.HasPrefix(salt, "$1$"):
		return 0, 0, cryptMD5
	case len(salt) >= 2 && isCryptB64(salt[0]) && isCryptB64(salt[1]):
		return 0, 0, cryptDES
	}
	return 0, 0, nil
}

// hasBadCryptSaltChar mirrors libxcrypt's check_badsalt_chars.
func hasBadCryptSaltChar(salt string) bool {
	for i := range len(salt) {
		if c := salt[i]; c <= ' ' || c >= 0x7f || strings.IndexByte("!*:;\\", c) >= 0 {
			return true
		}
	}
	return false
}

// cryptFailureToken is what the system's crypt() returns instead of a hash. It
// never equals the salt, so a stored "*0" cannot match.
func cryptFailureToken(salt string) string {
	if strings.HasPrefix(salt, "*0") {
		return "*1"
	}
	return "*0"
}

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
// The rounds= parameter is honored within 1000..999999999 (default 5000);
// libxcrypt, which Toast uses, refuses any other value.  The algorithm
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

func isCryptB64(c byte) bool { return strings.IndexByte(cryptB64Alphabet, c) >= 0 }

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

// parseSHACryptSalt parses "$5$[rounds=N$]salt" or "$6$[rounds=N$]salt" as
// libxcrypt does: a salt that starts with "rounds=" must continue with a number
// in range, without a leading zero or sign, and a '$'.
func parseSHACryptSalt(salt string) (saltValue string, rounds int, roundsGiven bool, err error) {
	rest := salt[3:]
	rounds = shaCryptRoundsDefault
	if after, found := strings.CutPrefix(rest, "rounds="); found {
		digits, value, terminated := strings.Cut(after, "$")
		n, err := strconv.ParseUint(digits, 10, 64)
		if !terminated || err != nil || digits[0] == '0' || n < shaCryptRoundsMin || n > shaCryptRoundsMax {
			return "", 0, false, fmt.Errorf("invalid rounds")
		}
		rest, rounds, roundsGiven = value, int(n), true
	}
	return cryptSaltValue(rest, shaCryptSaltLenMax), rounds, roundsGiven, nil
}

// cryptSaltValue ends the salt at the next '$' (the hash separator) and cuts it
// to the longest salt the method uses.
func cryptSaltValue(rest string, maxLen int) string {
	value, _, _ := strings.Cut(rest, "$")
	return value[:min(len(value), maxLen)]
}

// cryptMD5 implements Poul-Henning Kamp's MD5-crypt ($1$), the algorithm used
// by glibc crypt(3) for the "$1$" prefix.
func cryptMD5(password, salt string) (string, error) {
	saltValue := cryptSaltValue(salt[len("$1$"):], md5CryptSaltLenMax)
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
// by glibc crypt(3) for the "$5$" prefix.  rounds= is honored within
// 1000..999999999 (default 5000).
func cryptSHA256(password, salt string) (string, error) {
	saltValue, rounds, roundsGiven, err := parseSHACryptSalt(salt)
	if err != nil {
		return "", err
	}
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
// by glibc crypt(3) for the "$6$" prefix.  rounds= is honored within
// 1000..999999999 (default 5000).
func cryptSHA512(password, salt string) (string, error) {
	saltValue, rounds, roundsGiven, err := parseSHACryptSalt(salt)
	if err != nil {
		return "", err
	}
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

// cryptSHA1 is NetBSD's sha1crypt, "$sha1$<rounds>$<salt>".
func cryptSHA1(password, salt string) (string, error) {
	saltValue, rounds, err := parseSHA1CryptSalt(salt)
	if err != nil || uint64(rounds) > math.MaxUint32 {
		return "", fmt.Errorf("invalid sha1crypt salt")
	}
	key := cryptkdf.KeySHA1Crypt([]byte(password), []byte(saltValue), uint32(rounds))
	return fmt.Sprintf("$sha1$%d$%s$%s", rounds, saltValue, key), nil
}

// parseSHA1CryptSalt reads the rounds as C's strtoul does: nothing is 0, a sign
// is allowed, and a negative or oversized number is a huge one.
func parseSHA1CryptSalt(salt string) (saltValue string, rounds int, err error) {
	digits, rest, found := strings.Cut(strings.TrimPrefix(salt, "$sha1$"), "$")
	saltValue, _, _ = strings.Cut(rest, "$")
	for i := range len(saltValue) {
		found = found && isCryptB64(saltValue[i])
	}
	if !found || saltValue == "" {
		return "", 0, fmt.Errorf("invalid sha1crypt salt")
	}
	if digits == "" {
		return saltValue, 0, nil
	}
	n, err := strconv.ParseInt(digits, 10, 64)
	if errors.Is(err, strconv.ErrSyntax) {
		return "", 0, err
	}
	if err != nil || n < 0 {
		return saltValue, math.MaxInt, nil
	}
	return saltValue, int(n), nil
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

// parseBcryptSalt parses "$2a$NN$" and the 22 characters that encode the 16 salt
// bytes; anything after them is ignored.
func parseBcryptSalt(salt string) (cost int, rawSalt []byte, err error) {
	cost, err = parseBcryptCost(salt)
	if err != nil {
		return 0, nil, err
	}
	if len(salt) < 7+22 {
		return 0, nil, fmt.Errorf("invalid bcrypt salt: too short")
	}
	rawSalt, err = cryptbcrypt.Base64Decode([]byte(salt[7 : 7+22]))
	if err != nil || len(rawSalt) != 16 {
		return 0, nil, fmt.Errorf("invalid bcrypt salt")
	}
	return cost, rawSalt, nil
}

// cryptBcrypt implements bcrypt ($2a$, $2b$, $2x$, $2y$)
func cryptBcrypt(password, salt string) (string, error) {
	cost, rawSalt, err := parseBcryptSalt(salt)
	if err != nil {
		return "", err
	}
	prefix := salt[:4]

	key := []byte(password)
	if prefix == "$2x$" {
		key = bcrypt2xSchedule(key)
	}
	hash, err := cryptbcrypt.GenerateFromPasswordSalt(key, rawSalt, cost)
	if err != nil {
		return "", err
	}

	// GenerateFromPasswordSalt emits $2a$. The other corrected variants differ
	// only in the marker; 2x uses the historical schedule synthesized above.
	return prefix + string(hash[4:]), nil
}

// cryptDES implements traditional Unix DES crypt: the two salt characters and 11
// characters of hash. Only the first 8 bytes of the password count.
func cryptDES(password, salt string) (string, error) {
	return cryptDESPlatform(password, salt[:2])
}

// randomDESSalt is the salt crypt() uses when it is given none.
func randomDESSalt() string {
	var salt [2]byte
	rand.Read(salt[:])
	for i := range salt {
		salt[i] = cryptB64Alphabet[salt[i]&0x3f]
	}
	return string(salt[:])
}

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
	bytes, failed := decodeDigestInput(ctx, scratch[:0], str.Str())
	if failed.IsError() {
		return failed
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
	key, failed := decodeDigestInput(ctx, keyScratch[:0], keyVal.Str())
	if failed.IsError() {
		return failed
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
	data, failed := decodeDigestInput(ctx, dataScratch[:0], str.Str())
	if failed.IsError() {
		return failed
	}

	var keyScratch [hmacBlockSize]byte
	key, failed := decodeDigestInput(ctx, keyScratch[:0], keyVal.Str())
	if failed.IsError() {
		return failed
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
	key, failed := decodeDigestInput(ctx, keyScratch[:0], keyVal.Str())
	if failed.IsError() {
		return failed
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

	prefixStr := prefix.Str()
	method, count, ok := parseCryptPrefix(prefixStr)
	if !ok || (method == "" && prefixStr != "" &&
		(len(prefixStr) < 2 || !isCryptB64(prefixStr[0]) || !isCryptB64(prefixStr[1]))) {
		return types.Raise(types.NewErr(types.E_INVARG), "Invalid prefix", prefix)
	}

	// Decode the random data as binary string
	var randomScratch [64]byte
	randomBytes, hasErr := appendDecodedBinary(randomScratch[:0], randomVal.Str())
	if hasErr {
		return types.Raise(types.NewErr(types.E_INVARG), "Invalid binary input", randomVal)
	}

	var out [64]byte
	result := append(out[:0], method...)
	need := 3
	switch method {
	case "":
		need = 2
	case "$2a$", "$2x$", "$2y$":
		need = 16
	}
	// Toast's bcrypt salt generator has no "$2x$" variant.
	if len(randomBytes) < need || method == "$2x$" {
		return types.Err(types.E_INVARG)
	}

	switch method {
	case "":
		result = append(result, cryptB64Alphabet[randomBytes[0]&0x3f], cryptB64Alphabet[randomBytes[1]&0x3f])
	case "$1$":
		result = appendCryptSalt(result, randomBytes, 2)
	case "$5$", "$6$":
		if count != 0 {
			result = fmt.Appendf(result, "rounds=%d$", count)
		}
		result = appendCryptSalt(result, randomBytes, 4)
	default:
		if count == 0 {
			count = 5
		}
		result = fmt.Appendf(result, "%02d$", count)
		result = append(result, bcryptBase64Encode(randomBytes[:16])...)
	}
	return types.Ok(types.NewStr(string(result)))
}

// appendCryptSalt appends the crypt-alphabet encoding of data, four characters
// for each complete group of three bytes, up to maxGroups groups.
func appendCryptSalt(dst, data []byte, maxGroups int) []byte {
	for range min(len(data)/3, maxGroups) {
		v := uint(data[0]) | uint(data[1])<<8 | uint(data[2])<<16
		dst = append(dst, cryptB64Alphabet[v&0x3f], cryptB64Alphabet[v>>6&0x3f], cryptB64Alphabet[v>>12&0x3f], cryptB64Alphabet[v>>18])
		data = data[3:]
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

	count := int(int32(countVal.Int())) // Toast reads the count into a C int.
	if count < 0 || count > 10000 {
		return types.Raise(types.NewErr(types.E_INVARG), "Invalid count", countVal)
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
		function("decode_binary", Ambient, builtinDecodeBinary, 1, 2, 2, -1).memoized(),
		function("crypt", Ambient, builtinCrypt, 1, 2, 2, 2),
		function("string_hash", Pure, builtinStringHash, 1, 3, 2, 2, -1),
		function("binary_hash", Ambient, builtinBinaryHash, 1, 3, 2, 2, -1).memoized(),
		function("value_hash", Ambient, builtinValueHash, 1, 3, -1, 2, -1),
		function("string_hmac", Ambient, builtinStringHmac, 2, 4, 2, 2, 2, -1).memoized(),
		function("binary_hmac", Ambient, builtinBinaryHmac, 2, 4, 2, 2, 2, -1).memoized(),
		function("value_hmac", Ambient, builtinValueHmac, 2, 4, -1, 2, 2, -1),
		function("salt", Pure, builtinSalt, 2, 2, 2, 2),
		function("random_bytes", Ambient, builtinRandomBytes, 1, 1, 0),
	}
}
