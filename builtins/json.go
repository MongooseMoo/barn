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

	// A map may repeat a member name ([1 -> x, "1" -> y]). Preserve
	// explicitly encoded binary tabs in raw string tokens.
	var buf bytes.Buffer
	enc := jsontext.NewEncoder(&buf,
		jsontext.EscapeForJS(true),
		jsontext.PreserveRawStrings(true),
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
	return types.Ok(types.NewStr(normalizeJSONEscapes(string(data))))
}

// jsonGenerator writes MOO values as JSON tokens.
// embeddedTypes: when true, add type suffixes (|obj, |err, and on map keys |int, |float)
type jsonGenerator struct {
	enc                  *jsontext.Encoder
	embeddedTypes        bool
	disableBinaryEscapes bool
	maxBytes             int64
}

func (g *jsonGenerator) token(t jsontext.Token) types.ErrorCode {
	if err := g.enc.WriteToken(t); err != nil {
		return types.E_INVARG
	}
	return g.checkSize()
}

func (g *jsonGenerator) raw(v jsontext.Value) types.ErrorCode {
	if err := g.enc.WriteValue(v); err != nil {
		return types.E_INVARG
	}
	return g.checkSize()
}

func (g *jsonGenerator) writeString(text string, binaryTabs []int) types.ErrorCode {
	// A raw tab takes two bytes and a binary tab takes six. Other escapes
	// can only increase the token's minimum width.
	minimumSize := g.enc.OutputOffset() + int64(len(text)) + 2 + int64(strings.Count(text, "\t")) + 4*int64(len(binaryTabs))
	if g.maxBytes > 0 && minimumSize > g.maxBytes {
		return types.E_QUOTA
	}
	if len(binaryTabs) == 0 {
		return g.token(jsontext.String(text))
	}

	encoded := []byte{'"'}
	start := 0
	for _, tab := range binaryTabs {
		// AppendQuote substitutes U+FFFD for invalid UTF-8, like WriteToken.
		quoted, _ := jsontext.AppendQuote(nil, text[start:tab])
		encoded = append(encoded, quoted[1:len(quoted)-1]...)
		encoded = append(encoded, `\u0009`...)
		start = tab + 1
	}
	quoted, _ := jsontext.AppendQuote(nil, text[start:])
	encoded = append(encoded, quoted[1:]...)
	return g.raw(encoded)
}

func (g *jsonGenerator) checkSize() types.ErrorCode {
	size := g.enc.OutputOffset()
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
		return g.raw(jsontext.Value(s))

	case types.TYPE_STR:
		return g.writeMOOString(v.Str())

	case types.TYPE_BOOL:
		return g.token(jsontext.Bool(v.Bool()))

	case types.TYPE_OBJ, types.TYPE_ANON, types.TYPE_ERR:
		s, code := g.scalarText(v)
		if code != types.E_NONE {
			return code
		}
		return g.writeString(s, nil)

	case types.TYPE_LIST:
		if code := g.token(jsontext.BeginArray); code != types.E_NONE {
			return code
		}
		for i := 1; i <= v.Len(); i++ {
			if code := g.write(v.Get(i)); code != types.E_NONE {
				return code
			}
		}
		return g.token(jsontext.EndArray)

	case types.TYPE_MAP:
		if code := g.token(jsontext.BeginObject); code != types.E_NONE {
			return code
		}
		// Tree order — Toast's generate_json iterates the rbtree (mapforeach)
		// with no re-sort, and Pairs() is that traversal.
		for _, pair := range v.Pairs() {
			if code := g.writeMemberName(pair[0]); code != types.E_NONE {
				return code
			}
			if code := g.write(pair[1]); code != types.E_NONE {
				return code
			}
		}
		return g.token(jsontext.EndObject)

	case types.TYPE_WAIF:
		return types.E_INVARG
	default:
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
	if g.embeddedTypes {
		return fmt.Sprintf("#%d|obj", v.ID()), types.E_NONE
	}
	return fmt.Sprintf("#%d", v.ID()), types.E_NONE
}

func (g *jsonGenerator) writeMemberName(key types.Value) types.ErrorCode {
	if key.Type() == types.TYPE_STR {
		return g.writeMOOString(key.Str())
	}
	name, code := g.memberName(key)
	if code != types.E_NONE {
		return code
	}
	return g.writeString(name, nil)
}

// memberName is the JSON object member name for a non-string MOO map key.
func (g *jsonGenerator) memberName(key types.Value) (string, types.ErrorCode) {
	if key.Type() == types.TYPE_WAIF || (isObjectRef(key) && key.IsAnonymous()) {
		return "", types.E_INVARG
	}
	if !g.embeddedTypes {
		return key.String(), types.E_NONE
	}
	// In embedded mode, keys get type annotations
	switch key.Type() {
	case types.TYPE_INT:
		return fmt.Sprintf("%d|int", key.Int()), types.E_NONE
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

func (g *jsonGenerator) writeMOOString(s string) types.ErrorCode {
	limit := int64(-1)
	if g.maxBytes > 0 {
		// Even an unescaped JSON string needs its two enclosing quotes.
		limit = g.maxBytes - g.enc.OutputOffset() - 2
		if limit < 0 {
			return types.E_QUOTA
		}
	}
	s, binaryTabs, ok := decodeBinaryEscapes(s, g.disableBinaryEscapes, limit)
	if !ok {
		return types.E_QUOTA
	}
	if g.embeddedTypes {
		if _, tag := splitEmbeddedType(s); tag != "" {
			s += "|str"
		}
	}
	return g.writeString(s, binaryTabs)
}

// formatJSONFloat formats a float with a decimal point for whole numbers
// (MOO semantics). NaN and the infinities have no JSON form.
func formatJSONFloat(f float64) (string, types.ErrorCode) {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return "", types.E_FLOAT
	}
	s := strconv.FormatFloat(f, 'g', 15, 64)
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
		pairs := make([][2]types.Value, 0)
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
	var result strings.Builder
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b != '\t' && (b == '~' || b < 32 || b > 126) {
			if limit > 0 && result.Len()+3 > limit {
				return types.Err(types.E_QUOTA)
			}
			fmt.Fprintf(&result, "~%02X", b)
		} else {
			if limit > 0 && result.Len() == limit {
				return types.Err(types.E_QUOTA)
			}
			result.WriteByte(b)
		}
	}
	return types.Ok(types.NewStr(result.String()))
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

// normalizeJSONEscapes uppercases the hexadecimal digits of Unicode escapes.
func normalizeJSONEscapes(s string) string {
	var result strings.Builder
	i := 0
	for i < len(s) {
		if i+1 < len(s) && s[i] == '\\' {
			next := s[i+1]
			if next == 'u' && i+5 < len(s) {
				// The encoder emits four hex digits after a Unicode escape.
				hex := s[i+2 : i+6]
				result.WriteString("\\u")
				result.WriteString(strings.ToUpper(hex))
				i += 6
			} else {
				// Other escape sequences pass through unchanged
				result.WriteString(s[i : i+2])
				i += 2
			}
		} else {
			result.WriteByte(s[i])
			i++
		}
	}
	return result.String()
}

// decodeBinaryEscapes converts MOO binary escapes (~XX) to actual bytes
// Only decodes control characters (0x00-0x1F) so JSON can escape them as \uXXXX
// Other escapes (~20-~7F, ~80-~FF) stay as literal text
// A backslash before a tilde is removed in either mode, leaving a literal tilde.
// Return the byte offsets of binary tabs so they retain their JSON spelling.
func decodeBinaryEscapes(s string, disabled bool, limit int64) (string, []int, bool) {
	var result strings.Builder
	var binaryTabs []int
	i := 0
	for i < len(s) {
		if limit >= 0 && int64(result.Len()) == limit {
			return "", nil, false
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
					if b == '\t' {
						binaryTabs = append(binaryTabs, result.Len())
					}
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
	return result.String(), binaryTabs, true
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
		function("generate_json", Ambient, builtinGenerateJson, 1, 3, -1, 2, -1),
		function("parse_json", Ambient, builtinParseJson, 1, 2, 2, 2),
	}
}
