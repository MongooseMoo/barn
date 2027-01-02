package builtins

import (
	"net/url"
	"strings"

	"github.com/MongooseMoo/barn/types"
)

// curlEscapeLimit is the longest result, counting its NUL, that
// curl_easy_escape returns in the libcurl 7.88 of the stock oracle.
const curlEscapeLimit = 24_000_000

// urlCodingAllowed is the outbound check of curl.cc, which Mongoose's fork lacks.
func urlCodingAllowed(ctx *Execution) bool {
	return ctx.RuntimeOptions.OutboundNetwork || ctx.RuntimeOptions.OfflineURLCoding
}

func builtinUrlEncode(ctx *Execution, args []types.Value) types.Result {
	if !urlCodingAllowed(ctx) {
		return outboundDisabled()
	}
	s := args[0].Str()
	limit := ctx.Session.maxStringConcatFor(ctx.Context)
	if len(s) >= curlEscapeLimit/3 || limit > 0 && len(s) > limit/3 {
		size := len(s)
		for i := 0; i < len(s); i++ {
			c := s[i]
			switch {
			case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
			case c == '-' || c == '_' || c == '.' || c == '~':
			default:
				// The final format uses three bytes for every escaped byte,
				// including spaces, which QueryEscape first writes as '+'.
				size += 2
			}
		}
		if size >= curlEscapeLimit {
			return types.Err(types.E_INVARG)
		}
		if limit > 0 && size > limit {
			return ctx.spaceResult()
		}
	}
	return types.Ok(types.NewStr(strings.ReplaceAll(url.QueryEscape(s), "+", "%20")))
}

func builtinUrlDecode(ctx *Execution, args []types.Value) types.Result {
	if !urlCodingAllowed(ctx) {
		return outboundDisabled()
	}
	return types.Ok(types.NewStr(toastURLDecode(args[0].Str())))
}

func toastURLDecode(s string) string {
	var out strings.Builder
	start := 0
	for pos := 0; pos+2 < len(s); {
		next := strings.IndexByte(s[pos:], '%')
		if next < 0 || pos+next+2 >= len(s) {
			break
		}
		pos += next
		hi, okHi := fromHex(s[pos+1])
		lo, okLo := fromHex(s[pos+2])
		if !okHi || !okLo {
			pos++
			continue
		}
		if start == 0 {
			out.Grow(len(s))
		}
		out.WriteString(s[start:pos])
		b := hi<<4 | lo
		if b == 0 {
			return out.String()
		}
		out.WriteByte(b)
		pos += 3
		start = pos
	}
	if start == 0 {
		return s
	}
	out.WriteString(s[start:])
	return out.String()
}

func fromHex(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	default:
		return 0, false
	}
}

func urlDescriptors() []Descriptor {
	return []Descriptor{
		function("url_encode", Ambient, builtinUrlEncode, 1, 1, 2).repeatable(),
		function("url_decode", Ambient, builtinUrlDecode, 1, 1, 2).repeatable(),
	}
}
