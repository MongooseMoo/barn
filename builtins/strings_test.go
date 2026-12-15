package builtins

import (
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestCommandLiteralRuns(t *testing.T) {
	ctx := newTestExecution()
	raw := "a~\x00\x1f \x7e\x7f\xffz"
	const encoded = "a~7E~00~1F ~7E~7F~FFz"
	if got := EncodeRawToBinary([]byte(raw)); got != encoded {
		t.Fatalf("raw binary = %q", got)
	}
	if got := builtinEncodeBinary(ctx, []types.Value{types.NewSingletonList(types.NewStr(raw))}); !got.IsNormal() || got.Val.Str() != encoded {
		t.Fatalf("encode_binary = %+v", got)
	}
	subject := types.NewStr("X")
	match := buildMatchResult(subject, types.NewCharView(subject), []int{0, 1})
	template := types.NewStr("a%%b%0%1%c")
	if got := builtinSubstitute(ctx, []types.Value{template, match}); got.Error != types.E_INVARG {
		t.Fatalf("bad escape = %+v", got)
	}
	template = types.NewStr("a%%b%0%1\xff")
	if got := builtinSubstitute(ctx, []types.Value{template, match}); !got.IsNormal() || got.Val.Str() != "a%bX\xff" {
		t.Fatalf("substitute = %+v", got)
	}
}

func TestMatchRawPatternBytes(t *testing.T) {
	// The pattern built by tostr(chr(255, l), #3) in #2178.
	const pattern = "\xff\xdb\xdb\"\\#3"
	ctx := newTestExecution()
	for _, name := range []string{"match", "rmatch"} {
		for _, subject := range []string{" ", "\xdb" + pattern[1:], pattern} {
			got := admitTestBuiltin(name, ctx, strArgs(subject, pattern))
			if !got.IsNormal() {
				t.Fatalf("%s(%q, %q) raised %v", name, subject, pattern, got.Error)
			}
			if subject != pattern {
				if got.Val.Len() != 0 {
					t.Errorf("%s(%q, %q) = %v, want no match", name, subject, pattern, got.Val)
				}
			} else if got.Val.Len() != 4 || got.Val.Get(1).Int() != 1 || got.Val.Get(2).Int() != 7 || got.Val.Get(4).Str() != subject {
				t.Errorf("%s(%q, %q) = %v, want positions 1..7 and original subject", name, subject, pattern, got.Val)
			}
		}
	}
}

func TestMooPatternPercentEscapesAreLiteralByDefault(t *testing.T) {
	pattern, _, err := translateMOOPattern("%.", true)
	if err != nil {
		t.Fatalf("translateMOOPattern failed: %v", err)
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		t.Fatalf("compiled pattern %q failed: %v", pattern, err)
	}
	if !re.MatchString(".") {
		t.Fatalf("%q did not match literal dot", pattern)
	}
	if re.MatchString("x") {
		t.Fatalf("%q matched non-dot character", pattern)
	}

	pattern, _, err = translateMOOPattern("%d", true)
	if err != nil {
		t.Fatalf("translateMOOPattern failed: %v", err)
	}
	re = regexp.MustCompile(pattern)
	if !re.MatchString("d") || re.MatchString("1") {
		t.Fatalf("%%d translated to %q, want literal d", pattern)
	}
}

func TestMooPatternPercentWordBoundaryEscapes(t *testing.T) {
	re, err := cachedMOOPattern("%bbar", true, false)
	if err != nil {
		t.Fatal(err)
	}
	loc, err := re.find("foo bar")
	if err != nil || loc == nil || loc[0] != 4 || loc[1] != 7 {
		t.Fatalf("%%bbar matched %v (error %v), want [4 7]", loc, err)
	}
}

func TestSubstituteRejectsMalformedMatchData(t *testing.T) {
	ctx := newTestExecution()
	template := types.NewStr("x")

	tests := []struct {
		name  string
		match types.Value
	}{
		{
			name:  "empty match result",
			match: types.NewList(nil),
		},
		{
			name: "out of range full match",
			match: types.NewList([]types.Value{
				types.NewInt(1),
				types.NewInt(9),
				types.NewList([]types.Value{
					types.NewList([]types.Value{types.NewInt(0), types.NewInt(-1)}),
					types.NewList([]types.Value{types.NewInt(0), types.NewInt(-1)}),
					types.NewList([]types.Value{types.NewInt(0), types.NewInt(-1)}),
					types.NewList([]types.Value{types.NewInt(0), types.NewInt(-1)}),
					types.NewList([]types.Value{types.NewInt(0), types.NewInt(-1)}),
					types.NewList([]types.Value{types.NewInt(0), types.NewInt(-1)}),
					types.NewList([]types.Value{types.NewInt(0), types.NewInt(-1)}),
					types.NewList([]types.Value{types.NewInt(0), types.NewInt(-1)}),
					types.NewList([]types.Value{types.NewInt(0), types.NewInt(-1)}),
				}),
				types.NewStr("abc"),
			}),
		},
		{
			name: "wrong group count",
			match: types.NewList([]types.Value{
				types.NewInt(1),
				types.NewInt(3),
				types.NewList(nil),
				types.NewStr("abc"),
			}),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res := admitTestBuiltin("substitute", ctx, []types.Value{template, tc.match})
			if res.Flow != types.FlowException || res.Error != types.E_INVARG {
				t.Fatalf("builtinSubstitute = flow %v error %v value %v, want E_INVARG", res.Flow, res.Error, res.Val)
			}
		})
	}
}

func TestSubstituteUnusedCaptureSubstitutesEmptyString(t *testing.T) {
	ctx := newTestExecution()
	groups := make([]types.Value, 9)
	for i := range groups {
		groups[i] = types.NewList([]types.Value{types.NewInt(0), types.NewInt(-1)})
	}
	match := types.NewList([]types.Value{
		types.NewInt(1),
		types.NewInt(3),
		types.NewList(groups),
		types.NewStr("abc"),
	})

	res := admitTestBuiltin("substitute", ctx, []types.Value{types.NewStr("group=[%1]"), match})
	if res.Flow != types.FlowNormal {
		t.Fatalf("builtinSubstitute flow = %v error = %v, want normal", res.Flow, res.Error)
	}
	got := res.Val.Str()
	if got != "group=[]" {
		t.Fatalf("substitute result = %q, want group=[]", got)
	}
}

func TestSubstituteUnusedFullMatchSubstitutesEmptyString(t *testing.T) {
	ctx := newTestExecution()
	groups := make([]types.Value, 9)
	for i := range groups {
		groups[i] = unusedMatchGroup
	}
	match := types.NewList([]types.Value{
		types.NewInt(0),
		types.NewInt(-1),
		types.NewList(groups),
		types.NewStr(""),
	})

	res := admitTestBuiltin("substitute", ctx, []types.Value{types.NewStr("%0"), match})
	if !res.IsNormal() || res.Val.Type() != types.TYPE_STR || res.Val.Str() != "" {
		t.Fatalf("substitute returned %+v, want an empty string", res)
	}
}

func TestSubstituteChecksPendingStringLimitBeforeExpansion(t *testing.T) {
	ctx := newTestExecution()
	subject := strings.Repeat("a", 1021)
	match := admitTestBuiltin("match", ctx, []types.Value{types.NewStr(subject), types.NewStr("a+")})
	if !match.IsNormal() || match.Val.Len() != 4 {
		t.Fatalf("match(%d bytes, a+) returned %+v", len(subject), match)
	}
	ctx.ServerOptions = &task.PendingServerOptions{
		MaxStringConcat:    len(subject),
		MaxConcatCatchable: true,
	}

	result := admitTestBuiltin("substitute", ctx, []types.Value{types.NewStr("%0"), match.Val})
	if !result.IsNormal() || result.Val.Str() != subject {
		t.Fatalf("substitute at its byte limit = flow %v error %v, want the complete match", result.Flow, result.Error)
	}

	// The second expansion exceeds the limit before the invalid escape is read.
	result = admitTestBuiltin("substitute", ctx, []types.Value{types.NewStr("%0%0%q"), match.Val})
	if result.Flow != types.FlowException || result.Error != types.E_QUOTA {
		t.Fatalf("substitute over pending byte limit = flow %v error %v, want E_QUOTA", result.Flow, result.Error)
	}
}

func TestSubstituteMultibyteSubject(t *testing.T) {
	ctx := newTestExecution()
	match := admitTestBuiltin("match", ctx, []types.Value{types.NewStr("é猫x"), types.NewStr("%(.%)x")})
	if !match.IsNormal() || match.Val.Len() != 4 {
		t.Fatalf("match returned %+v, want a match result", match)
	}
	// A zero-width capture at the end of the subject is valid as well.
	groups := match.Val.Get(3).Set(3, types.NewList([]types.Value{types.NewInt(4), types.NewInt(3)}))
	match.Val = match.Val.Set(3, groups)

	for _, tc := range []struct {
		template string
		want     string
	}{
		{template: "OK", want: "OK"},
		{template: "%%", want: "%"},
		{template: "[%0:%1:%2:%3:%1]", want: "[猫x:猫:::猫]"},
	} {
		result := admitTestBuiltin("substitute", ctx, []types.Value{types.NewStr(tc.template), match.Val})
		if !result.IsNormal() || result.Val.Str() != tc.want {
			t.Errorf("substitute(%q) returned %+v, want %q", tc.template, result, tc.want)
		}
	}

	// The ninth capture is invalid in character positions, but valid in bytes.
	groups = groups.Set(9, types.NewList([]types.Value{types.NewInt(1), types.NewInt(4)}))
	invalidMatch := match.Val.Set(3, groups)
	result := admitTestBuiltin("substitute", ctx, []types.Value{types.NewStr("OK"), invalidMatch})
	if result.Flow != types.FlowException || result.Error != types.E_INVARG {
		t.Errorf("substitute with malformed unused capture returned %+v, want E_INVARG", result)
	}
}

func BenchmarkSubstituteLiteral(b *testing.B) {
	for _, size := range []int{64, 4096, 32768} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			ctx := newTestExecution()
			subject := types.NewStr("é" + strings.Repeat("a", size-len("é")))
			match := admitTestBuiltin("match", ctx, []types.Value{subject, types.NewStr("^.")})
			if !match.IsNormal() || match.Val.Len() != 4 {
				b.Fatalf("match returned %+v, want a match result", match)
			}
			args := []types.Value{types.NewStr("OK"), match.Val}
			b.ReportAllocs()
			for b.Loop() {
				result := admitTestBuiltin("substitute", ctx, args)
				if !result.IsNormal() || result.Val.Str() != "OK" {
					b.Fatalf("substitute returned %+v, want OK", result)
				}
			}
		})
	}
}

func TestExplodeChecksPendingListLimit(t *testing.T) {
	ctx := newTestExecution()
	args := []types.Value{types.NewStr(strings.Repeat("é,,", 30)), types.NewStr(",")}
	ctx.ServerOptions = &task.PendingServerOptions{
		MaxListValueBytes:  MinListValueBytesLimit,
		MaxConcatCatchable: true,
	}

	// Omitting empty pieces keeps the output below the limit. Keeping them
	// exceeds it even though both calls use the same input.
	result := admitTestBuiltin("explode", ctx, args)
	if !result.IsNormal() || result.Val.Len() != 30 || result.Val.Get(30).Str() != "é" {
		t.Fatalf("explode omitting empty pieces returned %+v, want 30 pieces", result)
	}
	args = append(args, types.NewInt(1))
	result = admitTestBuiltin("explode", ctx, args)
	if result.Flow != types.FlowException || result.Error != types.E_QUOTA {
		t.Fatalf("explode over pending byte limit = flow %v error %v, want E_QUOTA", result.Flow, result.Error)
	}

	// At the exact byte limit, retaining all 61 pieces succeeds.
	pieces := make([]types.Value, 61)
	for i := range pieces {
		pieces[i] = types.NewStr("")
		if i < 60 && i%2 == 0 {
			pieces[i] = types.NewStr("é")
		}
	}
	ctx.ServerOptions.MaxListValueBytes = types.ListBytes(pieces)
	result = admitTestBuiltin("explode", ctx, args)
	if !result.IsNormal() || result.Val.Len() != len(pieces) || types.ValueBytes(result.Val) != ctx.ServerOptions.MaxListValueBytes {
		t.Fatalf("explode at its byte limit returned %+v, want %d pieces", result, len(pieces))
	}
}

func TestExplodeSplitsOnFirstDelimiterByte(t *testing.T) {
	ctx := newTestExecution()
	result := admitTestBuiltin("explode", ctx, strArgs("\xc3abc\xc3\xc3def\xc3", "éunused", 1))
	want := []string{"", "abc", "", "def", ""}
	if !result.IsNormal() || result.Val.Len() != len(want) {
		t.Fatalf("explode returned %+v, want %d pieces", result, len(want))
	}
	for i, piece := range want {
		if got := result.Val.Get(i + 1).Str(); got != piece {
			t.Errorf("explode piece %d = %q, want %q", i+1, got, piece)
		}
	}
}

func TestRindexNegativeOffsetBeforeNeedleReturnsZero(t *testing.T) {
	result := admitTestBuiltin("rindex", newTestExecution(), []types.Value{
		types.NewStr("aaaa"),
		types.NewStr("aa"),
		types.NewInt(0),
		types.NewInt(-4),
	})
	if !result.IsNormal() {
		t.Fatalf("builtinRindex flow = %v error = %v, want normal", result.Flow, result.Error)
	}
	if got := result.Val.Int(); got != 0 {
		t.Fatalf("builtinRindex = %d, want 0", got)
	}
}

// Issue #1152: Toast's regex compiler rejects a pattern ending in a lone
// escape, so match() and rmatch() raise E_INVARG. "%%" is a quoted '%' and
// a '%' inside a class is literal; both still compile.
func TestMatchTrailingPercentRaisesInvarg(t *testing.T) {
	for _, pattern := range []string{"%", "a%", "x%", "%%%"} {
		for name, fn := range map[string]func(*Execution, []types.Value) types.Result{
			"match": builtinMatch, "rmatch": builtinRmatch,
		} {
			for _, subject := range []string{"", "x", "a%"} {
				r := fn(nil, []types.Value{types.NewStr(subject), types.NewStr(pattern)})
				if r.Flow != types.FlowException || r.Error != types.E_INVARG {
					t.Errorf("%s(%q, %q) = %+v, want E_INVARG", name, subject, pattern, r)
				}
			}
		}
	}
	for _, pattern := range []string{"%%", "[%]", "a%%"} {
		r := builtinMatch(nil, []types.Value{types.NewStr("a%"), types.NewStr(pattern)})
		if r.Flow == types.FlowException {
			t.Errorf("match(%q, %q) raised %v, want a match", "a%", pattern, r.Error)
		}
	}
}

// Toast reads the index/rindex offset into a C int, so only its low 32 bits
// count (issue #1145). Expected values are from the ToastStunt oracle.
func TestIndexOffsetKeepsLow32Bits(t *testing.T) {
	cases := []struct {
		name      string
		haystack  string
		needle    string
		offset    int64
		want      int64
		wantError types.ErrorCode
	}{
		{"rindex", "b", "%b\tb$\t", 9223372036854775807, 0, types.E_NONE},
		{"rindex", "abcabc", "abc", 4294967295, 1, types.E_NONE},
		{"rindex", "abcabc", "abc", 4294967296, 4, types.E_NONE},
		{"rindex", "abcabc", "abc", 2147483648, 0, types.E_NONE},
		{"rindex", "abcabc", "abc", -4294967296, 4, types.E_NONE},
		{"index", "b", "x", 9223372036854775807, 0, types.E_INVARG},
		{"index", "abcabc", "abc", 4294967299, 1, types.E_NONE},
		{"index", "abcabc", "abc", -4294967296, 1, types.E_NONE},
	}
	for _, tc := range cases {
		result := admitTestBuiltin(tc.name, newTestExecution(), []types.Value{
			types.NewStr(tc.haystack),
			types.NewStr(tc.needle),
			types.NewInt(0),
			types.NewInt(tc.offset),
		})
		if tc.wantError != types.E_NONE {
			if result.Flow != types.FlowException || result.Error != tc.wantError {
				t.Errorf("%s(%q, %q, 0, %d) flow = %v error = %v, want %v",
					tc.name, tc.haystack, tc.needle, tc.offset, result.Flow, result.Error, tc.wantError)
			}
			continue
		}
		if !result.IsNormal() {
			t.Errorf("%s(%q, %q, 0, %d) flow = %v error = %v, want normal",
				tc.name, tc.haystack, tc.needle, tc.offset, result.Flow, result.Error)
			continue
		}
		if got := result.Val.Int(); got != tc.want {
			t.Errorf("%s(%q, %q, 0, %d) = %d, want %d", tc.name, tc.haystack, tc.needle, tc.offset, got, tc.want)
		}
	}
}
