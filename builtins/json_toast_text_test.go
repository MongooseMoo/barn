package builtins

import (
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// ToastStunt 2.8.1 gave every result here (yajl_lex.c, yajl_encode.c and
// json.cc handle_number).
func TestParseJSONToastText(t *testing.T) {
	str := types.NewStr
	longZero := "0." + strings.Repeat("0", 400)
	for _, test := range []struct {
		name, json, mode string
		want             types.Value
		code             types.ErrorCode
	}{
		{name: "vertical tab and form feed", json: "\v[1,\f2\v]", want: types.NewList2(types.NewInt(1), types.NewInt(2))},
		{name: "vertical tab in a string", json: "\"a\vb\"", code: types.E_INVARG},

		{name: "leading zero", json: "012", want: types.NewInt(12)},
		{name: "negative leading zero", json: "-012", want: types.NewInt(-12)},
		{name: "leading zero before a fraction", json: "0123.5", want: types.NewInt(123)},
		{name: "leading zero in a list", json: "[01]", code: types.E_INVARG},
		{name: "zero before other text", json: "0x1F", want: types.NewInt(0)},
		{name: "zero with a fraction", json: "0.5", want: types.NewFloat(0.5)},
		{name: "lowest integer", json: "-9223372036854775807", want: types.NewInt(-9223372036854775807)},
		{name: "one below it", json: "-9223372036854775808", want: types.NewFloat(-9223372036854775808)},
		{name: "above the highest integer", json: "9223372036854775808", want: types.NewFloat(9223372036854775808)},

		{name: "overflow", json: "1e400", code: types.E_INVARG},
		{name: "underflow to zero", json: "1e-400", code: types.E_INVARG},
		{name: "huge negative exponent", json: "1e-99999999999", code: types.E_INVARG},
		{name: "zero with an exponent", json: "0e-400", want: types.NewFloat(0)},
		{name: "long zero", json: longZero, want: types.NewFloat(0)},
		{name: "inexact subnormal", json: "1e-310", code: types.E_INVARG},
		{name: "smallest normal", json: "2.2250738585072014e-308", want: types.NewFloat(minNormal)},
		{name: "rounds up to the smallest normal", json: "2.2250738585072011e-308", code: types.E_INVARG},

		{name: "low surrogate", json: `"\ude00"`, want: str("~ED~B8~80")},
		{name: "high surrogate and a letter escape", json: `"\ud83d\u0041"`, want: str("~F0~9F~91~81")},
		{name: "two high surrogates", json: `"\ud83d\ud83d"`, want: str("~F0~9F~90~BD")},
		{name: "high surrogate and a character", json: `"\ud83dxy"`, want: str("?y")},
		{name: "high surrogate and a short escape", json: `"\ud83d\nb"`, want: str("?nb")},
		{name: "high surrogate at the end", json: `"\ud83d"`, want: str("?")},
		{name: "high surrogate and an escaped quote", json: `"\ud83d\"x"`, want: str(`?"x`)},
		{name: "high surrogate and an escaped backslash", json: `"\ud83d\\nb"`, want: str("?~0Ab")},
		{name: "high surrogate and a last backslash", json: `"\ud83d\\"`, want: str(`?"`)},
		{name: "cut escape after a skipped backslash", json: `"\ud83d\\u"`, want: str("?~00")},

		{name: "error name case", json: `"e_perm|err"`, mode: "embedded-types", want: types.NewErr(types.E_PERM)},
	} {
		t.Run(test.name, func(t *testing.T) {
			args := []types.Value{str(test.json)}
			if test.mode != "" {
				args = append(args, str(test.mode))
			}
			result := builtinParseJson(newTestExecution(), args)
			if test.code != types.E_NONE {
				if result.Error != test.code {
					t.Fatalf("parse_json(%q) = %+v, want %s", test.json, result, test.code)
				}
				return
			}
			if !result.IsNormal() || result.Val.Type() != test.want.Type() || result.Val.String() != test.want.String() {
				t.Fatalf("parse_json(%q) = %+v, want %s", test.json, result, test.want)
			}
		})
	}
}

// yajl_string_encode2 copies the digits of a binary escape, so they keep
// their case, and escapes no character above 127.
func TestGenerateJSONToastText(t *testing.T) {
	for _, test := range []struct{ text, want string }{
		{"~0b~1F~1f~0B", `\u000b\u001F\u001f\u000B`},
		{"\v\x1f", `\u000B\u001F`},
		{"~0A~0a~0C~0c~0D~0d~08~09", `\n\n\f\f\r\r\b\u0009`},
		{"a\u2028b\u2029c", "a\u2028b\u2029c"},
		{`\~0b\\~0b`, `~0b\\~0b`},
		{"~~0b~0~1", `~\u000b~0~1`},
	} {
		result := builtinGenerateJson(newTestExecution(), []types.Value{types.NewStr(test.text)})
		if want := `"` + test.want + `"`; !result.IsNormal() || result.Val.Str() != want {
			t.Errorf("generate_json(%q) = %+v, want %s", test.text, result, want)
		}
	}
}
