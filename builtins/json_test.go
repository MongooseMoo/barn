package builtins

import (
	"bytes"
	"encoding/json/jsontext"
	"testing"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestJSONOverQuotaStringDoesNotGrowEncoderOutput(t *testing.T) {
	for _, text := range []string{"abcd", "\tx", "~09"} {
		var output bytes.Buffer
		g := jsonGenerator{enc: jsontext.NewEncoder(&output), maxBytes: 4}
		if code := g.write(types.NewStr(text)); code != types.E_QUOTA {
			t.Fatalf("generate %q returned %s, want E_QUOTA", text, code)
		}
		if output.Len() != 0 {
			t.Errorf("generate %q wrote %d bytes before refusing the token", text, output.Len())
		}
	}
}

func TestJSONEscapedBackslashRoundTrip(t *testing.T) {
	for _, mode := range []string{"common-subset", "embedded-types"} {
		for _, text := range []string{`\t`, `\uabcd`, `\\t`, `\u0009`, "\\\t"} {
			t.Run(mode+"/"+text, func(t *testing.T) {
				ctx := newTestExecution()
				mode := types.NewStr(mode)
				value := types.NewStr(text)
				for _, input := range []types.Value{value, types.NewMap([][2]types.Value{{value, value}})} {
					encoded := admitTestBuiltin("generate_json", ctx, []types.Value{input, mode})
					if !encoded.IsNormal() {
						t.Fatalf("generate_json: %+v", encoded)
					}
					decoded := admitTestBuiltin("parse_json", ctx, []types.Value{encoded.Val, mode})
					if !decoded.IsNormal() || decoded.Val.String() != input.String() {
						t.Fatalf("round trip via %q: %+v, want %v", encoded.Val.Str(), decoded, input)
					}
				}
			})
		}
	}
}

func TestJSONMixedEscapes(t *testing.T) {
	ctx := newTestExecution()
	input := types.NewStr("\u2028" + `\u001a` + "~1Aé" + "\xff")
	result := admitTestBuiltin("generate_json", ctx, []types.Value{input})
	const wantJSON = `"\u2028\\u001a\u001Aé�"`
	if !result.IsNormal() || result.Val.Str() != wantJSON {
		t.Fatalf("generate_json: %+v, want %q", result, wantJSON)
	}
	result = admitTestBuiltin("parse_json", ctx, []types.Value{result.Val})
	const wantMOO = `~E2~80~A8\u001a~1Aé�`
	if !result.IsNormal() || result.Val.Str() != wantMOO {
		t.Fatalf("parse_json: %+v, want %q", result, wantMOO)
	}
}

func TestJSONGenerationAfterPartialFailure(t *testing.T) {
	ctx := newTestExecution()
	input := types.NewList([]types.Value{types.NewObj(42), types.NewStr("~09"), types.NewStr("~1a")})
	embedded := types.NewStr("embedded-types")
	first := builtinGenerateJson(ctx, []types.Value{input, embedded})
	const want = `["#42|obj","\u0009","\u001A"]`
	if !first.IsNormal() || first.Val.Str() != want {
		t.Fatalf("first JSON = %+v, want %s", first, want)
	}
	invalid := types.NewList([]types.Value{input, types.NewAnon(1)})
	if result := builtinGenerateJson(ctx, []types.Value{invalid}); result.Error != types.E_INVARG {
		t.Fatalf("anonymous object = %+v, want E_INVARG", result)
	}
	const escaped = `["#42","~09","~1a"]`
	result := builtinGenerateJson(ctx, []types.Value{input, types.NewStr("common-subset"), types.NewInt(1)})
	if !result.IsNormal() || result.Val.Str() != escaped {
		t.Fatalf("JSON after failure = %+v, want %s", result, escaped)
	}
	if first.Val.Str() != want {
		t.Fatalf("later generation changed previously returned JSON to %s", first.Val.Str())
	}
}

func TestJSONTaskValueQuotas(t *testing.T) {
	const encodedRawTabSize = len(`"\t"`)
	const encodedBinaryTabSize = len(`"\u0009"`)
	const encodedCollectionSize = len(`{"\u0009":[1.5,"\t"]}`)
	listSize := ValueBytes(types.NewList([]types.Value{types.NewInt(1)}))
	mapSize := ValueBytes(types.NewMap([][2]types.Value{{types.NewStr("k"), types.NewInt(1)}}))
	tab := types.NewStr("\t")
	binaryTab := types.NewStr("~09")
	list := types.NewList([]types.Value{types.NewFloat(1.5), tab})
	collection := types.NewMap([][2]types.Value{{binaryTab, list}})
	for _, tc := range []struct {
		name, builtin, mode              string
		input                            types.Value
		stringLimit, listLimit, mapLimit int
	}{
		{"generate raw tab", "generate_json", "", tab, encodedRawTabSize, 0, 0},
		{"generate binary tab", "generate_json", "", binaryTab, encodedBinaryTabSize, 0, 0},
		{"generate collection", "generate_json", "embedded-types", collection, encodedCollectionSize, 0, 0},
		{"parse string", "parse_json", "", types.NewStr(`"\u0000"`), 3, 0, 0},
		{"parse typed string", "parse_json", "embedded-types", types.NewStr(`"\u0000|str"`), 3, 0, 0},
		{"parse nested key", "parse_json", "", types.NewStr(`[{"ab":1}]`), 2, 0, 0},
		{"parse nested list", "parse_json", "", types.NewStr(`{"k":[1]}`), 0, listSize, 0},
		{"parse nested map", "parse_json", "", types.NewStr(`[{"k":1}]`), 0, 0, mapSize},
		{"parse typed key", "parse_json", "embedded-types", types.NewStr(`{"12|int":1}`), 0, 0, ValueBytes(types.NewMap([][2]types.Value{{types.NewInt(12), types.NewInt(1)}}))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := newTestExecution()
			limits := &task.PendingServerOptions{
				MaxStringConcat:    tc.stringLimit,
				MaxListValueBytes:  tc.listLimit,
				MaxMapValueBytes:   tc.mapLimit,
				MaxConcatCatchable: true,
			}
			ctx.PendingEffects = []task.PendingEffect{{Kind: task.PendingEffectServerOptions, ServerOptions: limits}}
			args := []types.Value{tc.input}
			if tc.mode != "" {
				args = append(args, types.NewStr(tc.mode))
			}
			if result := admitTestBuiltin(tc.builtin, ctx, args); !result.IsNormal() {
				t.Fatalf("at quota: %+v", result)
			}
			switch {
			case tc.stringLimit > 0:
				limits.MaxStringConcat--
			case tc.listLimit > 0:
				limits.MaxListValueBytes--
			case tc.mapLimit > 0:
				limits.MaxMapValueBytes--
			}
			assertQuota(t, tc.builtin, admitTestBuiltin(tc.builtin, ctx, args))
			limits.MaxConcatCatchable = false
			if result := admitTestBuiltin(tc.builtin, ctx, args); result.Reason != types.ExceptionReasonSecondsBudget {
				t.Fatalf("noncatchable quota: %+v, want task abort", result)
			}
		})
	}
}

func TestGenerateJsonModeAndBinaryEscapes(t *testing.T) {
	ctx := newTestExecution()
	for _, mode := range []string{"common-subset", "CoMmOn-SuBsEt", "embedded-types", "EmBeDdEd-TyPeS"} {
		for _, test := range []struct {
			flag     types.Value
			disabled bool
		}{
			{types.NewInt(0), false},
			{types.NewInt(1), true},
			{types.NewList(nil), false},
			{types.NewList([]types.Value{types.NewInt(0)}), true},
			{types.NewStr(""), false},
			{types.NewStr("yes"), true},
		} {
			t.Run(mode+"/"+test.flag.String(), func(t *testing.T) {
				value := types.NewList([]types.Value{
					types.NewStr("~00~08~09~0a~0C~0d~1F~20~ff"),
					types.NewMap([][2]types.Value{{types.NewStr("~09"), types.NewStr("~0a")}}),
					types.NewStr(`\~0a`),
				})
				want := `["\u0000\b\u0009\n\f\r\u001F~20~ff",{"\u0009":"\n"},"~0a"]`
				if test.disabled {
					want = `["~00~08~09~0a~0C~0d~1F~20~ff",{"~09":"~0a"},"~0a"]`
				}
				res := admitTestBuiltin("generate_json", ctx, []types.Value{value, types.NewStr(mode), test.flag})
				if res.IsError() || res.Val.Str() != want {
					t.Fatalf("generate_json = %v (%v), want %s", res.Val, res.Error, want)
				}
			})
		}
	}
	for _, mode := range []string{"", "pretty", "pretty-embedded", "not-embedded-types", "common-subset "} {
		t.Run("invalid/"+mode, func(t *testing.T) {
			res := admitTestBuiltin("generate_json", ctx, []types.Value{types.NewInt(1), types.NewStr(mode)})
			if !res.IsError() || res.Error != types.E_INVARG {
				t.Fatalf("generate_json = %v (%v), want E_INVARG", res.Val, res.Error)
			}
		})
	}
	res := admitTestBuiltin("generate_json", ctx, []types.Value{types.NewStr("~0a")})
	if res.IsError() || res.Val.Str() != `"\n"` {
		t.Fatalf("default generate_json = %v (%v)", res.Val, res.Error)
	}
	info := builtinFunctionInfo(ctx, []types.Value{types.NewStr("generate_json")})
	wantTypes := types.NewList([]types.Value{types.NewInt(-1), types.NewInt(2), types.NewInt(-1)})
	if info.IsError() || info.Val.Get(2).Int() != 1 || info.Val.Get(3).Int() != 3 || info.Val.Get(4).String() != wantTypes.String() {
		t.Fatalf("function_info(generate_json) = %v (%v)", info.Val, info.Error)
	}
}

// Distinct MOO keys can share a JSON member name; generate_json writes both,
// as Toast does, even though parse_json rejects such a document.
func TestGenerateJsonWritesRepeatedMemberNames(t *testing.T) {
	ctx := newTestExecution()
	value := types.NewMap([][2]types.Value{
		{types.NewInt(1), types.NewStr("number")},
		{types.NewStr("1"), types.NewStr("string")},
	})
	res := admitTestBuiltin("generate_json", ctx, []types.Value{value})
	if want := `{"1":"number","1":"string"}`; !res.IsNormal() || res.Val.Str() != want {
		t.Fatalf("generate_json = flow %v error %v value %v, want %s", res.Flow, res.Error, res.Val, want)
	}
}

// Toast's parse_json accepts only "common-subset" and "embedded-types", in any
// case, and raises E_INVARG for any other mode string, even before a valid
// document (issue #1173: parse_json("1", "\t") returned 1).
func TestParseJsonDiagnosticProfile(t *testing.T) {
	ctx := newTestExecution()
	args := []types.Value{types.NewStr("abc")}
	for _, detailed := range []bool{false, true} {
		ctx.RuntimeOptions.JSONDiagnostics = detailed
		got := admitTestBuiltin("parse_json", ctx, args)
		want := "Invalid argument"
		if detailed {
			want = "lexical error: invalid char in json text.                                         abc                      (right here) ------^ "
		}
		if got.Error != types.E_INVARG || got.ErrorMessage() != want {
			t.Fatalf("diagnostics=%v: got %v %q, want E_INVARG %q", detailed, got.Error, got.ErrorMessage(), want)
		}
	}
}

func TestParseJsonMode(t *testing.T) {
	ctx := newTestExecution()
	doc := types.NewStr(`"#1|obj"`)
	for mode, want := range map[string]string{
		"common-subset":  `"#1|obj"`,
		"CoMmOn-SuBsEt":  `"#1|obj"`,
		"embedded-types": "#1",
		"EMBEDDED-TYPES": "#1",
	} {
		res := admitTestBuiltin("parse_json", ctx, []types.Value{doc, types.NewStr(mode)})
		if res.IsError() || res.Val.String() != want {
			t.Fatalf("parse_json(%q) = %v (%v), want %s", mode, res.Val, res.Error, want)
		}
	}
	for _, mode := range []string{"\t", "", "x", "embedded", "pretty", "not-embedded-types", "common-subset "} {
		res := admitTestBuiltin("parse_json", ctx, []types.Value{types.NewStr("1"), types.NewStr(mode)})
		if !res.IsError() || res.Error != types.E_INVARG {
			t.Fatalf("parse_json(\"1\", %q) = %v (%v), want E_INVARG", mode, res.Val, res.Error)
		}
	}
}

func TestParseJsonNullMapsToENone(t *testing.T) {
	ctx := newTestExecution()

	res := admitTestBuiltin("parse_json", ctx, []types.Value{types.NewStr(`null`)})
	if res.IsError() {
		t.Fatalf("parse_json(null) failed: %v", res.Error)
	}
	if res.Val.Type() != types.TYPE_ERR {
		t.Fatalf("parse_json(null) = %T, want ErrValue", res.Val)
	}
	if res.Val.Code() != types.E_NONE {
		t.Fatalf("parse_json(null) = %v, want E_NONE", res.Val.Code())
	}

	res = admitTestBuiltin("parse_json", ctx, []types.Value{types.NewStr(`[null]`)})
	if res.IsError() {
		t.Fatalf("parse_json([null]) failed: %v", res.Error)
	}
	if res.Val.Type() != types.TYPE_LIST {
		t.Fatalf("parse_json([null]) = %T, want ListValue", res.Val)
	}
	elem := res.Val.Get(1)
	if elem.Type() != types.TYPE_ERR || elem.Code() != types.E_NONE {
		t.Fatalf("parse_json([null])[1] = %#v, want E_NONE", res.Val.Get(1))
	}
}

// ToastStunt 2.8 parse_json fails when two members of one object map to the
// same MOO key (handle_end_map in json.cc).
func TestParseJsonRejectsDuplicateObjectKeys(t *testing.T) {
	tests := []struct {
		json string
		mode string
	}{
		{json: `{"a": 1, "a": 2}`},
		{json: `{"roles": [], "roles": ["_admin"]}`},
		{json: `{"a": 1, "b": 2, "a": 3}`},
		{json: `{"x": {"a": 1, "a": 2}}`},
		{json: `[1, {"a": 1, "a": 2}]`},
		{json: `{"a": 1, "A": 2}`},
		{json: `{"/": 1, "\/": 2}`},
		{json: `{"a": 1, "a": 2}`, mode: "common-subset"},
		{json: `{"a": 1, "a|str": 2}`, mode: "embedded-types"},
		{json: `{"#5|obj": 1, "5|obj": 2}`, mode: "embedded-types"},
	}

	ctx := newTestExecution()
	for _, test := range tests {
		t.Run(test.json+" "+test.mode, func(t *testing.T) {
			args := []types.Value{types.NewStr(test.json)}
			if test.mode != "" {
				args = append(args, types.NewStr(test.mode))
			}
			res := admitTestBuiltin("parse_json", ctx, args)
			if res.Flow != types.FlowException || res.Error != types.E_INVARG {
				t.Fatalf("parse_json(%q, %q) = flow %v error %v value %v, want E_INVARG", test.json, test.mode, res.Flow, res.Error, res.Val)
			}
		})
	}
}

func TestParseJsonAcceptsDistinctObjectKeys(t *testing.T) {
	tests := []struct {
		json string
		mode string
		want types.Value
	}{
		{json: `{"a": 1, "b": 2}`, want: types.NewMap([][2]types.Value{
			{types.NewStr("a"), types.NewInt(1)},
			{types.NewStr("b"), types.NewInt(2)},
		})},
		{json: `[{"a": 1}, {"a": 2}]`, want: types.NewList([]types.Value{
			types.NewMap([][2]types.Value{{types.NewStr("a"), types.NewInt(1)}}),
			types.NewMap([][2]types.Value{{types.NewStr("a"), types.NewInt(2)}}),
		})},
		{json: `{"a": {"a": 1}}`, want: types.NewMap([][2]types.Value{
			{types.NewStr("a"), types.NewMap([][2]types.Value{{types.NewStr("a"), types.NewInt(1)}})},
		})},
		{json: `{"1|int": 1, "1": 2}`, mode: "embedded-types", want: types.NewMap([][2]types.Value{
			{types.NewInt(1), types.NewInt(1)},
			{types.NewStr("1"), types.NewInt(2)},
		})},
		{json: `{"5|obj": 1}`, mode: "embedded-types", want: types.NewMap([][2]types.Value{
			{types.NewObj(5), types.NewInt(1)},
		})},
	}

	ctx := newTestExecution()
	for _, test := range tests {
		t.Run(test.json+" "+test.mode, func(t *testing.T) {
			args := []types.Value{types.NewStr(test.json)}
			if test.mode != "" {
				args = append(args, types.NewStr(test.mode))
			}
			res := admitTestBuiltin("parse_json", ctx, args)
			if !res.IsNormal() || !res.Val.Equal(test.want) {
				t.Fatalf("parse_json(%q, %q) = flow %v error %v value %v, want %v", test.json, test.mode, res.Flow, res.Error, res.Val, test.want)
			}
		})
	}
}

func TestParseJsonToastEscapeSemantics(t *testing.T) {
	tests := []struct {
		name string
		json string
		want string
	}{
		{name: "escaped backslash before t", json: `"a\\temp"`, want: `a\temp`},
		{name: "tab short escape", json: `"a\tb"`, want: "a\tb"},
		{name: "tab unicode escape", json: `"a\u0009b"`, want: "a~09b"},
		{name: "newline short escape", json: `"a\nb"`, want: "a~0Ab"},
		{name: "windows path", json: `"C:\\temp"`, want: `C:\temp`},
		{name: "backspace short escape", json: `"a\bb"`, want: "a~08b"},
		{name: "form feed short escape", json: `"a\fb"`, want: "a~0Cb"},
		{name: "carriage return short escape", json: `"a\rb"`, want: "a~0Db"},
		{name: "surrogate pair", json: `"\uD83D\uDE00"`, want: "~F0~9F~98~80"},
		{name: "private use character", json: `"\uE000"`, want: "~EE~80~80"},
		// The v1 decoder's internal escape marker began with this text and
		// decoded such a string to "~0A"; it is ordinary text.
		{name: "old escape marker text", json: `"\uE000barn-json-control-0-n~0A"`, want: "~EE~80~80barn-json-control-0-n~0A"},
	}

	ctx := newTestExecution()
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			res := admitTestBuiltin("parse_json", ctx, []types.Value{types.NewStr(test.json)})
			if res.IsError() {
				t.Fatalf("parse_json(%q) failed: %v", test.json, res.Error)
			}
			if got := res.Val.Str(); got != test.want {
				t.Fatalf("parse_json(%q) bytes = %v, want %v", test.json, []byte(got), []byte(test.want))
			}
		})
	}
}
