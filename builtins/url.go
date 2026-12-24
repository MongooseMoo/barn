package builtins

import (
	"net/url"
	"strings"

	"github.com/MongooseMoo/barn/types"
)

func builtinUrlEncode(ctx *Execution, args []types.Value) types.Result {
	s := args[0].Str()
	limit := ctx.Session.maxStringConcatFor(ctx.Context)
	if limit > 0 && len(s) > limit/3 {
		remaining := limit - len(s)
		if remaining < 0 {
			return ctx.spaceResult()
		}
		for i := 0; i < len(s); i++ {
			c := s[i]
			switch {
			case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
			case c == '-' || c == '_' || c == '.' || c == '~':
			default:
				// The final format uses three bytes for every escaped byte,
				// including spaces, which QueryEscape first writes as '+'.
				if remaining < 2 {
					return ctx.spaceResult()
				}
				remaining -= 2
			}
		}
	}
	return types.Ok(types.NewStr(strings.ReplaceAll(url.QueryEscape(s), "+", "%20")))
}

func builtinUrlDecode(ctx *Execution, args []types.Value) types.Result {
	return types.Ok(types.NewStr(toastURLDecode(args[0].Str())))
}

func toastURLDecode(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '%' || i+2 >= len(s) {
			out = append(out, s[i])
			continue
		}
		hi, okHi := fromHex(s[i+1])
		lo, okLo := fromHex(s[i+2])
		if !okHi || !okLo {
			out = append(out, s[i])
			continue
		}
		b := hi<<4 | lo
		if b == 0 {
			break
		}
		out = append(out, b)
		i += 2
	}
	return string(out)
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
		function("url_decode", Pure, builtinUrlDecode, 1, 1, 2),
	}
}
