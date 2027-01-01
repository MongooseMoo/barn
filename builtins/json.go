package builtins

import (
	"encoding/json/jsontext"
	"math"
	"math/big"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/MongooseMoo/barn/internal/floattext"
	"github.com/MongooseMoo/barn/types"
)

// maxJSONGenerateDepth bounds the nesting generate_json() writes, so that a
// pathological value cannot exhaust the Go stack.
const maxJSONGenerateDepth = 10000

// jsonGenerator appends MOO values to buf as JSON text.
// embeddedTypes: when true, add type suffixes (|obj, |err, and on map keys |int, |float)
type jsonGenerator struct {
	buf                  []byte
	depth                int
	embeddedTypes        bool
	disableBinaryEscapes bool
	maxBytes             int
}

var jsonGenerators = sync.Pool{New: func() any { return new(jsonGenerator) }}

func (g *jsonGenerator) release() {
	// Large results can outlive the call as strings. Keep only small scratch
	// buffers in the pool so an occasional large result need not leave a copy.
	if cap(g.buf) <= 64<<10 {
		jsonGenerators.Put(g)
	}
}

// builtinGenerateJson converts MOO value to JSON string
// Signature: generate_json(value [, mode [, disable_binary_escapes]]) → STR
func builtinGenerateJson(ctx *Execution, args []types.Value) types.Result {
	value := args[0]
	embeddedTypes := false

	// Parse options if provided
	if len(args) > 1 {
		optsVal := args[1]
		ok := optsVal.Type() == types.TYPE_STR
		if !ok {
			return types.Err(types.E_TYPE)
		}
		opts := optsVal.Str()
		switch {
		case strings.EqualFold(opts, "common-subset"):
		case strings.EqualFold(opts, "embedded-types"):
			embeddedTypes = true
		default:
			return types.Err(types.E_INVARG)
		}
	}

	g := jsonGenerators.Get().(*jsonGenerator)
	defer g.release()
	*g = jsonGenerator{
		buf: g.buf[:0], embeddedTypes: embeddedTypes,
		disableBinaryEscapes: len(args) == 3 && args[2].Truthy(),
		maxBytes:             ctx.Session.maxStringConcatFor(ctx.Context),
	}
	if code := g.write(value); code != types.E_NONE {
		if code == types.E_QUOTA {
			return ctx.spaceResult()
		}
		return types.Err(code)
	}
	return types.Ok(types.NewStr(string(g.buf)))
}

func (g *jsonGenerator) raw(text string) types.ErrorCode {
	if !g.fits(len(text)) {
		return types.E_QUOTA
	}
	g.buf = append(g.buf, text...)
	return types.E_NONE
}

func (g *jsonGenerator) fits(size int) bool {
	return g.maxBytes <= 0 || size <= g.maxBytes-len(g.buf)
}

func (g *jsonGenerator) write(v types.Value) types.ErrorCode {
	switch v.Type() {
	case types.TYPE_INT:
		var scratch [20]byte
		return g.raw(string(strconv.AppendInt(scratch[:0], v.Int(), 10)))

	case types.TYPE_FLOAT:
		// NaN and the infinities have no JSON form: Toast's yajl_gen_double
		// refuses them and generate_json raises E_INVARG.
		if !floatIsReal(v.Float()) {
			return types.E_INVARG
		}
		var scratch [32]byte
		return g.raw(string(floattext.Append(scratch[:0], v.Float())))

	case types.TYPE_STR:
		return g.writeString(v.Str())

	case types.TYPE_BOOL:
		return g.raw(strconv.FormatBool(v.Bool()))

	case types.TYPE_OBJ:
		return g.writeScalarString(v, "obj")

	case types.TYPE_ERR:
		return g.writeScalarString(v, "err")

	case types.TYPE_LIST:
		if code := g.open("["); code != types.E_NONE {
			return code
		}
		for i, element := range v.Elements() {
			if i > 0 {
				if code := g.raw(","); code != types.E_NONE {
					return code
				}
			}
			if code := g.write(element); code != types.E_NONE {
				return code
			}
		}
		g.depth--
		return g.raw("]")

	case types.TYPE_MAP:
		if code := g.open("{"); code != types.E_NONE {
			return code
		}
		// Walk in the same tree order as Pairs without materializing a slice.
		// A map may repeat a member name ([1 -> x, "1" -> y]).
		code := types.E_NONE
		first := true
		v.VisitMapPairs(func(key, value types.Value) bool {
			if !first {
				code = g.raw(",")
			}
			first = false
			if code == types.E_NONE {
				code = g.writeMemberName(key)
			}
			if code == types.E_NONE {
				code = g.raw(":")
			}
			if code == types.E_NONE {
				code = g.write(value)
			}
			return code == types.E_NONE
		})
		if code != types.E_NONE {
			return code
		}
		g.depth--
		return g.raw("}")

	default:
		// Anonymous objects and WAIFs cannot be serialized to JSON.
		return types.E_INVARG
	}
}

func (g *jsonGenerator) open(bracket string) types.ErrorCode {
	if g.depth++; g.depth > maxJSONGenerateDepth {
		return types.E_INVARG
	}
	return g.raw(bracket)
}

// writeMemberName writes a map key: a string as itself, any other scalar as
// its literal text (json.cc generate_key), so an infinite float is "inf.0".
func (g *jsonGenerator) writeMemberName(key types.Value) types.ErrorCode {
	switch key.Type() {
	case types.TYPE_STR:
		return g.writeString(key.Str())
	case types.TYPE_INT:
		return g.writeScalarString(key, "int")
	case types.TYPE_FLOAT:
		return g.writeScalarString(key, "float")
	case types.TYPE_BOOL:
		return g.writeScalarString(key, "bool")
	case types.TYPE_OBJ:
		return g.writeScalarString(key, "obj")
	case types.TYPE_ERR:
		return g.writeScalarString(key, "err")
	default:
		return types.E_INVARG
	}
}

// writeScalarString writes the literal of v, which needs no escapes, as a
// JSON string, with its type in embedded-types mode.
func (g *jsonGenerator) writeScalarString(v types.Value, tag string) types.ErrorCode {
	text := v.String()
	size := len(text) + 2
	if g.embeddedTypes {
		size += 1 + len(tag)
	}
	if !g.fits(size) {
		return types.E_QUOTA
	}
	g.buf = append(append(g.buf, '"'), text...)
	if g.embeddedTypes {
		g.buf = append(append(g.buf, '|'), tag...)
	}
	g.buf = append(g.buf, '"')
	return types.E_NONE
}

// writeString writes a MOO string as yajl_string_encode2 (yajl_encode.c)
// does. A binary escape ~00 to ~1F becomes the JSON escape of that control
// character, a \u one in the digits' own case; every other ~XX is text. A
// backslash before a tilde is dropped and the tilde is then text. An escape may
// pass the quota; the next check then refuses the string.
func (g *jsonGenerator) writeString(s string) types.ErrorCode {
	suffix := `"`
	if g.embeddedTypes {
		if _, tag := splitEmbeddedType(s); tag != "" {
			suffix = `|str"`
		}
	}
	g.buf = append(g.buf, '"')
	start := 0 // s[start:i] is text not yet copied
	for i := 0; i < len(s); {
		c := s[i]
		if c >= ' ' && c != '"' && c != '\\' && c != '~' && c < utf8.RuneSelf {
			i++
			continue
		}
		var short byte // the letter of a two-character escape
		next := i + 1
		switch {
		case c >= utf8.RuneSelf:
			r, width := utf8.DecodeRuneInString(s[i:])
			if r != utf8.RuneError || width != 1 {
				i += width
				continue
			}
		case c == '~':
			if g.disableBinaryEscapes || i+2 >= len(s) || s[i+1] != '0' && s[i+1] != '1' || !isHexDigit(s[i+2]) {
				i++
				continue
			}
			if s[i+1] == '0' {
				short = jsonBinaryEscapes[s[i+2]|0x20]
			}
			next = i + 3
		case c == '\\' && next < len(s) && s[next] == '~':
			next++
		default:
			short = jsonShortEscapes[c]
		}
		if !g.fits(i - start) {
			return types.E_QUOTA
		}
		g.buf = append(g.buf, s[start:i]...)
		switch {
		case short != 0:
			g.buf = append(g.buf, '\\', short)
		case c >= utf8.RuneSelf:
			g.buf = append(g.buf, "\uFFFD"...)
		case c == '~':
			g.buf = append(g.buf, '\\', 'u', '0', '0', s[i+1], s[i+2])
		case c == '\\':
			g.buf = append(g.buf, '~')
		default:
			const hex = "0123456789ABCDEF"
			g.buf = append(g.buf, '\\', 'u', '0', '0', hex[c>>4], hex[c&15])
		}
		i, start = next, next
	}
	if !g.fits(len(s) - start + len(suffix)) {
		return types.E_QUOTA
	}
	g.buf = append(append(g.buf, s[start:]...), suffix...)
	return types.E_NONE
}

// jsonShortEscapes holds the letter of each two-character escape by the
// character it stands for, and jsonBinaryEscapes by the lower-case second
// digit of its binary escape. ~09 has none: Toast writes \u0009 for it.
var (
	jsonShortEscapes  = [utf8.RuneSelf]byte{'"': '"', '\\': '\\', '\b': 'b', '\f': 'f', '\n': 'n', '\r': 'r', '\t': 't'}
	jsonBinaryEscapes = [utf8.RuneSelf]byte{'8': 'b', 'c': 'f', 'a': 'n', 'd': 'r'}
)

// builtinParseJson parses JSON string to MOO value
// Signature: parse_json(string [, mode]) → VALUE
// Modes: "common-subset", "embedded-types", or default (no mode)
func builtinParseJson(ctx *Execution, args []types.Value) types.Result {
	strVal := args[0]
	ok := strVal.Type() == types.TYPE_STR
	if !ok {
		return types.Err(types.E_TYPE)
	}

	// Parse optional mode argument
	embeddedTypes := false
	if len(args) == 2 {
		modeVal := args[1]
		if modeVal.Type() != types.TYPE_STR {
			return types.Err(types.E_TYPE)
		}
		// Toast accepts exactly the two mode names, in any case, and raises
		// E_INVARG for any other string (as generate_json does).
		mode := modeVal.Str()
		switch {
		case strings.EqualFold(mode, "common-subset"):
		case strings.EqualFold(mode, "embedded-types"):
			embeddedTypes = true
		default:
			return types.Err(types.E_INVARG)
		}
	}

	// Read just one JSON value and ignore what follows it, as Toast does:
	// parse_json("12abc") returns 12. Object names are checked after MOO
	// string and type decoding, which can preserve distinct JSON spellings.
	text := normalizeJSONSpace(strVal.Str())
	in := jsonInputs.Get().(*jsonInput)
	defer in.release(len(text))
	in.reader.Reset(text)
	in.dec.Reset(&in.reader, jsontext.AllowInvalidUTF8(true), jsontext.AllowDuplicateNames(true))
	parser := jsonParser{
		decoder: &in.dec, text: text, embeddedTypes: embeddedTypes,
		maxDepth:    int(serverIntOption(ctx, "json_max_parse_depth", 1000)),
		stringLimit: ctx.Session.maxStringConcatFor(ctx.Context),
		listLimit:   ctx.Session.ListValueLimitForTask(ctx.Context),
		mapLimit:    ctx.Session.MapValueLimitForTask(ctx.Context),
	}
	result := parser.read()
	if result.Error == types.E_QUOTA {
		return ctx.spaceResult()
	}
	if result.Error == types.E_INVARG && ctx.RuntimeOptions.JSONDiagnostics {
		message := parser.reason
		if parser.duplicateKey {
			message = formatJSONDiagnostic("parse error: client cancelled parse via callback return value", strVal.Str())
		} else if message == "" {
			message = jsonDiagnostic(&in.dec, text, strVal.Str())
		}
		return types.Raise(types.NewErr(types.E_INVARG), message, types.NewInt(0))
	}
	return result
}

type jsonInput struct {
	reader strings.Reader
	dec    jsontext.Decoder
}

var jsonInputs = sync.Pool{New: func() any { return new(jsonInput) }}

func (in *jsonInput) release(size int) {
	// Drop the input text, and keep only decoders that read small inputs so
	// the pool does not hold a large read buffer.
	in.reader.Reset("")
	in.dec.Reset(&in.reader)
	if size <= 64<<10 {
		jsonInputs.Put(in)
	}
}

type jsonParser struct {
	reason                           string
	duplicateKey                     bool
	decoder                          *jsontext.Decoder
	text                             string // what decoder reads; empty for curl()
	embeddedTypes                    bool
	maxDepth                         int
	stringLimit, listLimit, mapLimit int
}

// read consumes the next JSON value and checks its size as it is constructed.
func (p *jsonParser) read() types.Result {
	decoder := p.decoder
	if decoder.PeekKind() == '"' {
		return p.readString()
	}
	token, err := decoder.ReadToken()
	if err != nil {
		return types.Err(types.E_INVARG)
	}
	switch token.Kind() {
	case 'n':
		// MOO has no null; ToastStunt maps JSON null to the error value E_NONE.
		return types.Ok(types.NewErr(types.E_NONE))

	case 't', 'f':
		return types.Ok(types.NewBool(token.Bool()))

	case '0':
		number := token.String()
		if p.text != "" && decoder.StackDepth() == 0 && (number == "0" || number == "-0") {
			// The token ends at the zero, but Toast converts the text from
			// its start with strtol(), which reads "012" as 12.
			number = p.text[int(decoder.InputOffset())-len(number):]
		}
		value, ok := jsonNumberToMOO(number)
		if !ok {
			p.reason = "Number out of representable range"
			return types.Err(types.E_INVARG)
		}
		return types.Ok(value)

	case '[':
		if decoder.StackDepth() > p.maxDepth {
			p.reason = "JSON nesting depth exceeded"
			return types.Err(types.E_INVARG)
		}
		// JSON array becomes MOO list
		elements := make([]types.Value, 0)
		size := types.ListBytes(nil)
		for decoder.PeekKind() != ']' {
			element := p.read()
			if element.IsError() {
				return element
			}
			size += ValueBytes(element.Val)
			if p.listLimit > 0 && size > p.listLimit {
				return types.Err(types.E_QUOTA)
			}
			elements = append(elements, element.Val)
		}
		if _, err := decoder.ReadToken(); err != nil {
			return types.Err(types.E_INVARG)
		}
		if p.listLimit > 0 && size > p.listLimit {
			return types.Err(types.E_QUOTA)
		}
		return types.Ok(types.NewList(elements))

	case '{':
		if decoder.StackDepth() > p.maxDepth {
			p.reason = "JSON nesting depth exceeded"
			return types.Err(types.E_INVARG)
		}
		// JSON object becomes MOO map; names take the same conversion as strings.
		var inlinePairs [8][2]types.Value
		pairs := inlinePairs[:0]
		size := ValueBytes(types.NewEmptyMap())
		for decoder.PeekKind() != '}' {
			key := p.readString()
			if key.IsError() {
				return key
			}
			value := p.read()
			if value.IsError() {
				return value
			}
			size += types.MapEntryOverhead + ValueBytes(key.Val) + ValueBytes(value.Val)
			if p.mapLimit > 0 && size > p.mapLimit {
				return types.Err(types.E_QUOTA)
			}
			pairs = append(pairs, [2]types.Value{key.Val, value.Val})
		}
		if _, err := decoder.ReadToken(); err != nil {
			return types.Err(types.E_INVARG)
		}
		if p.mapLimit > 0 && size > p.mapLimit {
			return types.Err(types.E_QUOTA)
		}
		// NewMap replaces a repeated key, so a short map means two names collided.
		m := types.NewMap(pairs)
		if m.Len() != len(pairs) {
			p.duplicateKey = true
			return types.Err(types.E_INVARG)
		}
		return types.Ok(m)

	default:
		return types.Err(types.E_INVARG)
	}
}

// jsonNumberToMOO converts the number at the start of text as json.cc's
// handle_number does: an integer when it has no fraction or exponent and fits,
// otherwise a float. Toast's MININT is one above the lowest integer. A float
// too large, or too small to be exact, is refused.
func jsonNumberToMOO(text string) (types.Value, bool) {
	digits := len(text) - len(strings.TrimLeft(strings.TrimPrefix(text, "-"), "0123456789"))
	leadingZero := digits > 1 && strings.TrimPrefix(text[:digits], "-")[0] == '0'
	if digits == len(text) || leadingZero || !strings.ContainsRune(".eE", rune(text[digits])) {
		if integer, err := strconv.ParseInt(text[:digits], 10, 64); err == nil && integer != math.MinInt64 {
			return types.NewInt(integer), true
		}
	}
	floating, end := cStrtod(text)
	if math.IsInf(floating, 0) || floatUnderflows(text[:end], floating) {
		return types.None, false
	}
	return types.NewFloat(floating), true
}

// floatUnderflows reports whether strtod() sets ERANGE for decimal text that
// it converts to f: the value is inexact and, rounded to a float's precision,
// below the smallest normal number.
func floatUnderflows(text string, f float64) bool {
	f = math.Abs(f)
	if f > minNormal {
		return false
	}
	text = strings.ToLower(strings.TrimPrefix(text, "-"))
	mantissa, _, _ := strings.Cut(text, "e")
	digits := strings.Trim(strings.Replace(mantissa, ".", "", 1), "0")
	if digits == "" {
		return false
	}
	// A subnormal number has at most 767 significant digits.
	if f == 0 || f < minNormal && len(digits) > 767 {
		return true
	}
	// The copy lets the caller's text, which SetString retains, stay on its stack.
	exact, ok := new(big.Rat).SetString(strings.Clone(text))
	if !ok {
		return false
	}
	if f < minNormal {
		return exact.Cmp(new(big.Rat).SetFloat64(f)) != 0
	}
	// Half a unit in the last place below f at the full precision.
	half := new(big.Rat).SetFrac(big.NewInt(1), new(big.Int).Lsh(big.NewInt(1), 1022+54))
	return exact.Cmp(half.Sub(new(big.Rat).SetFloat64(f), half)) < 0
}

// readString preserves the escape spelling until MOO string conversion.
func (p *jsonParser) readString() types.Result {
	raw, err := p.decoder.ReadValue()
	if err != nil || raw.Kind() != '"' {
		return types.Err(types.E_INVARG)
	}
	limit := p.stringLimit
	if p.embeddedTypes {
		limit = 0
	}
	s, ok := decodeMOOJSONString(raw[1:len(raw)-1], limit)
	if !ok {
		return types.Err(types.E_QUOTA)
	}
	if p.embeddedTypes {
		text, tag := splitEmbeddedType(s)
		if tag == "str" {
			s = text
		} else if parsed, ok := parseEmbeddedType(text, tag); ok {
			return types.Ok(parsed)
		}
	}
	if p.embeddedTypes && p.stringLimit > 0 && len(s) > p.stringLimit {
		return types.Err(types.E_QUOTA)
	}
	return types.Ok(types.NewStr(s))
}

// splitEmbeddedType recognizes the final annotation, even on an empty prefix.
func splitEmbeddedType(s string) (string, string) {
	if i := strings.LastIndexByte(s, '|'); i >= 0 {
		switch tag := s[i+1:]; tag {
		case "int", "float", "str", "obj", "err", "bool":
			return s[:i], tag
		}
	}
	return s, ""
}

// parseEmbeddedType parses a type-annotated string like "123|int" or "#5|obj".
func parseEmbeddedType(text, tag string) (types.Value, bool) {
	switch tag {
	case "int":
		return types.NewInt(cStrtol(text)), true
	case "bool":
		return types.NewBool(text == "true"), true
	case "float":
		// strtod accepts a numeric prefix, returning zero if none is present.
		f, _ := cStrtod(text)
		return types.NewFloat(f), true
	case "obj":
		// Toast: strtol() of the text after an optional '#'.
		return types.NewObj(types.ObjID(cStrtol(strings.TrimPrefix(text, "#")))), true
	case "err":
		if errCode, ok := types.ErrorFromString(strings.ToUpper(text)); ok {
			return types.NewErr(errCode), true
		}
		return types.NewErr(types.E_NONE), true
	}
	return types.None, false
}

// cStrtol is C's strtol(s, &end, 10) on a 64-bit long: optional leading
// whitespace and sign, then the longest run of decimal digits, 0 when there
// are none, clamped to the int64 range.
func cStrtol(s string) int64 {
	s = strings.TrimLeft(s, " \t\n\v\f\r")
	negative := false
	if s != "" && (s[0] == '+' || s[0] == '-') {
		negative = s[0] == '-'
		s = s[1:]
	}
	var magnitude uint64
	for i := 0; i < len(s) && s[i] >= '0' && s[i] <= '9'; i++ {
		if magnitude > (math.MaxUint64-9)/10 {
			magnitude = math.MaxUint64
			break
		}
		magnitude = magnitude*10 + uint64(s[i]-'0')
	}
	if negative {
		if magnitude > uint64(math.MaxInt64)+1 {
			return math.MinInt64
		}
		return -int64(magnitude-1) - 1
	}
	if magnitude > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(magnitude)
}

// hexDigit returns the value of a hex digit and whether it's valid
func hexDigit(c byte) (int, bool) {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0'), true
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10, true
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10, true
	default:
		return 0, false
	}
}

// YAJL resets bytesConsumed when parse_complete feeds a final space.
// Earlier syntax errors use offset zero, unfinished input uses one.
func jsonDiagnostic(d *jsontext.Decoder, text, original string) string {
	tail := strings.TrimLeft(text[d.InputOffset():], " \t\r\n")
	return formatJSONDiagnostic(jsonFailureReason(d, tail), original)
}

func formatJSONDiagnostic(reason, original string) string {
	offset := 0
	if reason == "" {
		reason, offset = "unknown error", 1
	}
	sample := original[:min(len(original), 30+offset)]
	sample = strings.ReplaceAll(strings.ReplaceAll(sample, "\n", " "), "\r", " ")
	return reason + strings.Repeat(" ", 41-offset) + sample + strings.Repeat(" ", 22) + "(right here) ------^ "
}

func jsonFailureReason(d *jsontext.Decoder, tail string) string {
	// YAJL lexes a token before checking whether the current container
	// accepts it. A bad token can therefore precede a missing separator.
	if reason, complete := jsonTokenDiagnostic(tail); !complete {
		return reason
	}
	kind, count := d.StackIndex(d.StackDepth())
	if kind == '{' && count%2 == 1 {
		if tail[0] != ':' {
			return "parse error: object key and value must be separated by a colon (':')"
		}
		tail = tail[1:]
	} else if count != 0 {
		if tail[0] != ',' {
			if kind == '[' {
				return "parse error: after array element, I expect ',' or ']'"
			}
			return "parse error: after key and value, inside map, I expect ',' or '}'"
		}
		tail = tail[1:]
	}
	if count != 0 {
		tail = strings.TrimLeft(tail, " \t\r\n")
		if reason, complete := jsonTokenDiagnostic(tail); !complete {
			return reason
		}
	}
	if kind == '{' && count%2 == 0 && tail[0] != '"' {
		return "parse error: invalid object key (must be a string)"
	}
	return "parse error: unallowed token at this point in JSON text"
}

// An incomplete token with no lexical error uses the end-of-input marker.
func jsonTokenDiagnostic(tail string) (string, bool) {
	if tail == "" {
		return "", false
	}
	switch tail[0] {
	case '[', '{', ']', '}', ',', ':':
		return "", true
	case 't', 'f', 'n':
		if strings.HasPrefix(tail, "true") || strings.HasPrefix(tail, "false") || strings.HasPrefix(tail, "null") {
			return "", true
		}
		return "lexical error: invalid string in json text.", false
	case '"':
		for i := 1; i < len(tail); i++ {
			if tail[i] == '"' {
				return "", true
			}
			if tail[i] < ' ' {
				return "lexical error: invalid character inside string.", false
			}
			if tail[i] != '\\' {
				continue
			}
			i++
			if i == len(tail) {
				break
			}
			if tail[i] == 'u' {
				for j := 0; j < 4 && i+1 < len(tail); j++ {
					i++
					if _, ok := hexDigit(tail[i]); !ok {
						return "lexical error: invalid (non-hex) character occurs after '\\u' inside string.", false
					}
				}
			} else if !strings.ContainsRune("\"\\/bfnrt", rune(tail[i])) {
				return "lexical error: inside a string, '\\' occurs before a character which it may not.", false
			}
		}
		return "", false
	}
	const missing = "lexical error: malformed number, a digit is required after the "
	digits := func() bool {
		start := len(tail)
		tail = strings.TrimLeft(tail, "0123456789")
		return len(tail) != start
	}
	negative := tail[0] == '-'
	if negative {
		tail = tail[1:]
	}
	if !digits() {
		if negative {
			return missing + "minus sign.", false
		}
		return "lexical error: invalid char in json text.", false
	}
	if strings.HasPrefix(tail, ".") {
		tail = tail[1:]
		if !digits() {
			return missing + "decimal point.", false
		}
	}
	if len(tail) > 0 && (tail[0] == 'e' || tail[0] == 'E') {
		tail = tail[1:]
		if len(tail) > 0 && (tail[0] == '+' || tail[0] == '-') {
			tail = tail[1:]
		}
		if !digits() {
			return missing + "exponent.", false
		}
	}
	return "", true
}

func jsonDescriptors() []Descriptor {
	return []Descriptor{
		function("generate_json", Ambient, builtinGenerateJson, 1, 3, -1, 2, -1).memoized(),
		function("parse_json", Ambient, builtinParseJson, 1, 2, 2, 2).repeatable(),
	}
}
