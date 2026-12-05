package builtins

import (
	"bytes"
	"encoding/json/jsontext"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/MongooseMoo/barn/types"
)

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
	disableBinaryEscapes := len(args) == 3 && args[2].Truthy()

	// HTML characters and U+2028/U+2029 are escaped, invalid UTF-8 becomes
	// U+FFFD, and a map may repeat a member name ([1 -> x, "1" -> y]).
	var buf bytes.Buffer
	enc := jsontext.NewEncoder(&buf,
		jsontext.EscapeForHTML(true),
		jsontext.EscapeForJS(true),
		jsontext.AllowInvalidUTF8(true),
		jsontext.AllowDuplicateNames(true))
	g := jsonGenerator{
		enc: enc, embeddedTypes: embeddedTypes, disableBinaryEscapes: disableBinaryEscapes,
		maxBytes: int64(ctx.Session.maxStringConcatFor(ctx.Context)),
	}
	if code := g.write(value); code != types.E_NONE {
		if code == types.E_QUOTA {
			return ctx.spaceResult()
		}
		return types.Err(code)
	}

	// The encoder ends each top-level value with a newline.
	data := bytes.TrimSuffix(buf.Bytes(), []byte{'\n'})
	// Convert lowercase \uxxxx escapes to uppercase \uXXXX for MOO compatibility
	// Also convert \t to a \u escape to match MOO behavior
	return types.Ok(types.NewStr(normalizeJSONEscapes(data)))
}

// jsonGenerator writes MOO values as JSON tokens.
// embeddedTypes: when true, add type suffixes (|obj, |err, and on map keys |int, |float)
type jsonGenerator struct {
	enc                  *jsontext.Encoder
	embeddedTypes        bool
	disableBinaryEscapes bool
	maxBytes             int64
	extraTabBytes        int64
}

func (g *jsonGenerator) token(t jsontext.Token) types.ErrorCode {
	var extraTabBytes int64
	if t.Kind() == '"' {
		text := t.String()
		tabs := int64(strings.Count(text, "\t"))
		// A tab takes six normalized bytes, five more than its input byte.
		// Other escapes can only increase the token's minimum width.
		minimumSize := g.enc.OutputOffset() + g.extraTabBytes + int64(len(text)) + 2 + 5*tabs
		if g.maxBytes > 0 && minimumSize > g.maxBytes {
			return types.E_QUOTA
		}
		extraTabBytes = 4 * tabs
	}
	if err := g.enc.WriteToken(t); err != nil {
		return types.E_INVARG
	}
	g.extraTabBytes += extraTabBytes
	return g.checkSize()
}

func (g *jsonGenerator) checkSize() types.ErrorCode {
	size := g.enc.OutputOffset() + g.extraTabBytes
	if g.enc.StackDepth() == 0 {
		size-- // The encoder's trailing newline is discarded.
	}
	if g.maxBytes > 0 && size > g.maxBytes {
		return types.E_QUOTA
	}
	return types.E_NONE
}

func (g *jsonGenerator) write(v types.Value) types.ErrorCode {
	switch v.Type() {
	case types.TYPE_INT:
		return g.token(jsontext.Int(v.Int()))

	case types.TYPE_FLOAT:
		s, code := formatJSONFloat(v.Float())
		if code != types.E_NONE {
			return code
		}
		if err := g.enc.WriteValue(jsontext.Value(s)); err != nil {
			return types.E_INVARG
		}
		return g.checkSize()

	case types.TYPE_STR:
		text, code := g.stringText(v.Str())
		if code != types.E_NONE {
			return code
		}
		return g.token(jsontext.String(text))

	case types.TYPE_BOOL:
		return g.token(jsontext.Bool(v.Bool()))

	case types.TYPE_OBJ, types.TYPE_ANON, types.TYPE_ERR:
		s, code := g.scalarText(v)
		if code != types.E_NONE {
			return code
		}
		return g.token(jsontext.String(s))

	case types.TYPE_LIST:
		if code := g.token(jsontext.BeginArray); code != types.E_NONE {
			return code
		}
		for _, element := range v.Elements() {
			if code := g.write(element); code != types.E_NONE {
				return code
			}
		}
		return g.token(jsontext.EndArray)

	case types.TYPE_MAP:
		if code := g.token(jsontext.BeginObject); code != types.E_NONE {
			return code
		}
		// Walk in the same tree order as Pairs without materializing a slice.
		code := types.E_NONE
		v.VisitMapPairs(func(keyValue, value types.Value) bool {
			key, err := g.memberName(keyValue)
			code = err
			if code != types.E_NONE {
				return false
			}
			if code = g.token(jsontext.String(key)); code != types.E_NONE {
				return false
			}
			code = g.write(value)
			return code == types.E_NONE
		})
		if code != types.E_NONE {
			return code
		}
		return g.token(jsontext.EndObject)

	default:
		// Unsupported types (WAIF)
		return types.E_TYPE
	}
}

// scalarText is the JSON string text of an object reference or error value.
func (g *jsonGenerator) scalarText(v types.Value) (string, types.ErrorCode) {
	if v.Type() == types.TYPE_ERR {
		if g.embeddedTypes {
			return v.String() + "|err", types.E_NONE
		}
		return v.String(), types.E_NONE
	}
	// Anonymous objects cannot be serialized to JSON
	if v.IsAnonymous() {
		return "", types.E_INVARG
	}
	id := "#" + strconv.FormatInt(int64(v.ID()), 10)
	if g.embeddedTypes {
		id += "|obj"
	}
	return id, types.E_NONE
}

// memberName is the JSON object member name for a MOO map key.
func (g *jsonGenerator) memberName(key types.Value) (string, types.ErrorCode) {
	// Anonymous objects as map keys are invalid for JSON encoding.
	if isObjectRef(key) && key.IsAnonymous() {
		return "", types.E_INVARG
	}
	if key.Type() == types.TYPE_STR {
		return g.stringText(key.Str())
	}
	if !g.embeddedTypes {
		return key.String(), types.E_NONE
	}
	// In embedded mode, keys get type annotations
	switch key.Type() {
	case types.TYPE_INT:
		return strconv.FormatInt(key.Int(), 10) + "|int", types.E_NONE
	case types.TYPE_FLOAT:
		s, code := formatJSONFloat(key.Float())
		return s + "|float", code
	case types.TYPE_BOOL:
		return strconv.FormatBool(key.Bool()) + "|bool", types.E_NONE
	case types.TYPE_OBJ, types.TYPE_ANON, types.TYPE_ERR:
		return g.scalarText(key)
	default:
		return "", types.E_TYPE
	}
}

func (g *jsonGenerator) stringText(s string) (string, types.ErrorCode) {
	limit := int64(-1)
	if g.maxBytes > 0 {
		// Even an unescaped JSON string needs its two enclosing quotes.
		limit = g.maxBytes - g.enc.OutputOffset() - g.extraTabBytes - 2
		if limit < 0 {
			return "", types.E_QUOTA
		}
	}
	s, ok := decodeBinaryEscapes(s, g.disableBinaryEscapes, limit)
	if !ok {
		return "", types.E_QUOTA
	}
	if g.embeddedTypes {
		if _, tag := splitEmbeddedType(s); tag != "" {
			s += "|str"
		}
	}
	return s, types.E_NONE
}

// formatJSONFloat formats a float with a decimal point for whole numbers
// (MOO semantics). NaN and the infinities have no JSON form.
func formatJSONFloat(f float64) (string, types.ErrorCode) {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return "", types.E_FLOAT
	}
	s := fmt.Sprintf("%g", f)
	if !strings.ContainsAny(s, ".eE") {
		s += ".0"
	}
	return s, types.E_NONE
}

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
	// parse_json("12abc") returns 12. Invalid UTF-8 becomes U+FFFD. The
	// decoder rejects an object that repeats a member name.
	decoder := jsontext.NewDecoder(strings.NewReader(strVal.Str()), jsontext.AllowInvalidUTF8(true))
	parser := jsonParser{
		decoder: decoder, embeddedTypes: embeddedTypes,
		stringLimit: ctx.Session.maxStringConcatFor(ctx.Context),
		listLimit:   ctx.Session.ListValueLimitForTask(ctx.Context),
		mapLimit:    ctx.Session.MapValueLimitForTask(ctx.Context),
	}
	result := parser.read()
	if result.Error == types.E_QUOTA {
		return ctx.spaceResult()
	}
	return result
}

type jsonParser struct {
	decoder                          *jsontext.Decoder
	embeddedTypes                    bool
	stringLimit, listLimit, mapLimit int
}

// read consumes the next JSON value and checks its size as it is constructed.
func (p *jsonParser) read() types.Result {
	decoder := p.decoder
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
		value, ok := jsonNumberToMOO(token.String())
		if !ok {
			return types.Err(types.E_INVARG)
		}
		return types.Ok(value)

	case '"':
		return p.readString(token.String())

	case '[':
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
		// JSON object becomes MOO map; names take the same conversion as strings.
		var inlinePairs [8][2]types.Value
		pairs := inlinePairs[:0]
		size := ValueBytes(types.NewEmptyMap())
		for decoder.PeekKind() != '}' {
			name, err := decoder.ReadToken()
			if err != nil {
				return types.Err(types.E_INVARG)
			}
			// Convert the name first: the next decoder call voids the token.
			key := p.readString(name.String())
			if key.IsError() {
				return key
			}
			value := p.read()
			if value.IsError() {
				return value
			}
			size += ValueBytes(key.Val) + ValueBytes(value.Val)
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
			return types.Err(types.E_INVARG)
		}
		return types.Ok(m)

	default:
		return types.Err(types.E_INVARG)
	}
}

// jsonNumberToMOO converts JSON number text: an integer when it has no
// fraction or exponent and fits, otherwise a float.
func jsonNumberToMOO(text string) (types.Value, bool) {
	if !strings.ContainsAny(text, ".eE") {
		if integer, err := strconv.ParseInt(text, 10, 64); err == nil {
			return types.NewInt(integer), true
		}
	}
	floating, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return types.None, false
	}
	return types.NewFloat(floating), true
}

// readString converts a decoded JSON string or object member name.
func (p *jsonParser) readString(s string) types.Result {
	if p.embeddedTypes {
		text, tag := splitEmbeddedType(s)
		if tag == "str" {
			s = text
		} else if parsed, ok := parseEmbeddedType(text, tag); ok {
			return types.Ok(parsed)
		}
	}
	return encodeJSONDecodedBytes(s, p.stringLimit)
}

// encodeJSONDecodedBytes writes decoded JSON text as a MOO string: a tab
// stays a tab, a tilde and every other control or non-ASCII byte become a
// ~XX binary escape.
func encodeJSONDecodedBytes(s string, limit int) types.Result {
	if limit > 0 && len(s) > limit {
		return types.Err(types.E_QUOTA)
	}
	firstEscape := 0
	for firstEscape < len(s) && !needsMOOBinaryEscape(s[firstEscape]) {
		firstEscape++
	}
	if firstEscape == len(s) {
		return types.Ok(types.NewStr(s))
	}

	const hex = "0123456789ABCDEF"
	var result strings.Builder
	result.Grow(len(s))
	result.WriteString(s[:firstEscape])
	for i := firstEscape; i < len(s); i++ {
		b := s[i]
		if needsMOOBinaryEscape(b) {
			if limit > 0 && result.Len()+3 > limit {
				return types.Err(types.E_QUOTA)
			}
			result.WriteByte('~')
			result.WriteByte(hex[b>>4])
			result.WriteByte(hex[b&15])
		} else {
			if limit > 0 && result.Len() == limit {
				return types.Err(types.E_QUOTA)
			}
			result.WriteByte(b)
		}
	}
	return types.Ok(types.NewStr(result.String()))
}

func needsMOOBinaryEscape(b byte) bool {
	return b != '\t' && (b == '~' || b < 32 || b > 126)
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
		if text == "" {
			return types.NewErr(types.E_NONE), true
		}
		if errCode, ok := types.ErrorFromString(text); ok {
			return types.NewErr(errCode), true
		}
	}
	return types.None, false
}

// normalizeJSONEscapes converts JSON escapes to match MOO behavior:
// - \uxxxx -> \uXXXX (uppercase hex)
// - \t -> \u0009 (tab as unicode escape)
func normalizeJSONEscapes(data []byte) string {
	var result strings.Builder
	start := 0
	for offset := 0; offset < len(data); {
		next := bytes.IndexByte(data[offset:], '\\')
		if next < 0 {
			break
		}
		i := offset + next
		offset = i + 2 // Skip the entire escape, including an escaped backslash.
		switch data[i+1] {
		case 'u':
			// The encoder emits four hex digits after a Unicode escape.
			offset += 4
			for j := i + 2; j < offset; j++ {
				if data[j] >= 'a' && data[j] <= 'f' {
					data[j] -= 'a' - 'A'
				}
			}
		case 't':
			if start == 0 {
				result.Grow(len(data) + 4)
			}
			result.Write(data[start:i])
			result.WriteString("\\u0009")
			start = offset
		}
	}
	if start == 0 {
		return string(data)
	}
	result.Write(data[start:])
	return result.String()
}

// decodeBinaryEscapes converts MOO binary escapes (~XX) to actual bytes
// Only decodes control characters (0x00-0x1F) so JSON can escape them as \uXXXX
// Other escapes (~20-~7F, ~80-~FF) stay as literal text
// A backslash before a tilde is removed in either mode, leaving a literal tilde.
func decodeBinaryEscapes(s string, disabled bool, limit int64) (string, bool) {
	tilde := strings.IndexByte(s, '~')
	if tilde < 0 {
		return s, limit < 0 || int64(len(s)) <= limit
	}
	// Include a possible backslash immediately before the first tilde.
	start := tilde
	if start > 0 && s[start-1] == '\\' {
		start--
	}
	if limit >= 0 && int64(start) >= limit {
		return "", false
	}
	var result strings.Builder
	capacity := len(s)
	if limit >= 0 && limit < int64(capacity) {
		capacity = int(limit)
	}
	result.Grow(capacity)
	result.WriteString(s[:start])
	i := start
	for i < len(s) {
		if limit >= 0 && int64(result.Len()) == limit {
			return "", false
		}
		if i+1 < len(s) && s[i] == '\\' && s[i+1] == '~' {
			result.WriteByte('~')
			i += 2
			continue
		}
		if !disabled && i+2 < len(s) && s[i] == '~' {
			// Check for hex escape ~XX
			hex1, ok1 := hexDigit(s[i+1])
			hex2, ok2 := hexDigit(s[i+2])
			if ok1 && ok2 {
				b := byte(hex1<<4 | hex2)
				// Only decode control characters (0x00-0x1F)
				if b < 0x20 {
					result.WriteByte(b)
					i += 3
					continue
				}
				// Leave other escapes as literal ~XX
			}
		}
		result.WriteByte(s[i])
		i++
	}
	return result.String(), true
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

func jsonDescriptors() []Descriptor {
	return []Descriptor{
		function("generate_json", builtinGenerateJson, 1, 3, -1, 2, -1),
		function("parse_json", builtinParseJson, 1, 2, 2, 2),
	}
}
