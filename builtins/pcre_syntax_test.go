package builtins

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// Toast runs pcre_match()/pcre_replace() on PCRE2. These pin the PCRE features
// Go's RE2 regexp cannot express (moo-conformance-tests builtins/pcre.yaml,
// lookaround/backreference section, all Toast-green): every Mongoose `say`
// runs $url_utils.url_re, which ends in a negative lookbehind, through
// #1033:find_urls.

const mongooseURLRe = `(?:\w+://|www\.)[^ ,.?!#%=+][^ ]*(?<![.,;:!?)])`

func pcreMatchList(t *testing.T, subject, pattern string, caseMatters, findAll int64) types.Value {
	t.Helper()
	res := admitTestBuiltin("pcre_match", newTestExecution(), []types.Value{
		types.NewStr(subject), types.NewStr(pattern), types.NewInt(caseMatters), types.NewInt(findAll),
	})
	if res.Error != types.E_NONE {
		t.Fatalf("pcre_match(%q, %q): %v", subject, pattern, res.Error)
	}
	return res.Val
}

func pcreCapture(t *testing.T, entry types.Value, key string) (match string, pos []int64) {
	t.Helper()
	group, ok := entry.MapGet(types.NewStr(key))
	if !ok {
		t.Fatalf("no group %q in %v", key, entry)
	}
	m, _ := group.MapGet(types.NewStr("match"))
	p, _ := group.MapGet(types.NewStr("position"))
	for i := 1; i <= p.Len(); i++ {
		pos = append(pos, p.Get(i).Int())
	}
	return m.Str(), pos
}

func TestPcreMatchLookbehindURLPattern(t *testing.T) {
	if got := pcreMatchList(t, "Hello there, this is a benchmark message!", mongooseURLRe, 0, 1); got.Len() != 0 {
		t.Fatalf("plain speech matched: %v", got)
	}
	got := pcreMatchList(t, "see https://example.com/x, now", mongooseURLRe, 0, 1)
	if got.Len() != 1 {
		t.Fatalf("want one URL, got %v", got)
	}
	match, pos := pcreCapture(t, got.Get(1), "0")
	if match != "https://example.com/x" || !reflect.DeepEqual(pos, []int64{5, 25}) {
		t.Fatalf("got %q at %v", match, pos)
	}
}

func TestPcreMatchLookaroundAndBackreference(t *testing.T) {
	got := pcreMatchList(t, "price: $42 or $7", `(?<=\$)\d+`, 0, 1)
	if got.Len() != 2 {
		t.Fatalf("lookbehind: want 2 matches, got %v", got)
	}
	if m, _ := pcreCapture(t, got.Get(2), "0"); m != "7" {
		t.Fatalf("lookbehind second match = %q", m)
	}
	got = pcreMatchList(t, "foobar foobaz", `foo(?!bar)`, 0, 1)
	if _, pos := pcreCapture(t, got.Get(1), "0"); !reflect.DeepEqual(pos, []int64{8, 10}) {
		t.Fatalf("negative lookahead position = %v", pos)
	}
	got = pcreMatchList(t, "abcabc xyzxy", `(\w{3})\1`, 0, 1)
	whole, _ := pcreCapture(t, got.Get(1), "0")
	group, _ := pcreCapture(t, got.Get(1), "1")
	if got.Len() != 1 || whole != "abcabc" || group != "abc" {
		t.Fatalf("backreference: %v", got)
	}
}

// PCRE numbers capture groups left to right whatever their names; regexp2
// follows .NET and numbers unnamed groups first. The MOO-visible keys must be
// PCRE's: (?P<name>...)(...) yields "name" and "2", never "1".
func TestPcreMatchGroupKeysUsePCRENumbering(t *testing.T) {
	got := pcreMatchList(t, "John 42", `(?P<name>[A-Za-z]+) ([0-9]+)`, 0, 0)
	entry := got.Get(1)
	name, _ := pcreCapture(t, entry, "name")
	num, _ := pcreCapture(t, entry, "2")
	if name != "John" || num != "42" {
		t.Fatalf("name=%q 2=%q entry=%v", name, num, entry)
	}
	if _, ok := entry.MapGet(types.NewStr("1")); ok {
		t.Fatalf("unnamed group took .NET number 1: %v", entry)
	}
	// Omitting an unmatched unnamed group leaves the later group's key intact.
	got = pcreMatchList(t, "b", `(a)?(b)`, 0, 0)
	entry = got.Get(1)
	if _, ok := entry.MapGet(types.NewStr("1")); ok {
		t.Fatalf("non-participating group 1 is present: %v", entry)
	}
	if m, pos := pcreCapture(t, entry, "2"); m != "b" || !reflect.DeepEqual(pos, []int64{1, 1}) {
		t.Fatalf("group 2 = %q %v, want b at [1 1]", m, pos)
	}
}

func TestPcreCompiledCaptureGroups(t *testing.T) {
	for pattern, want := range map[string][]string{
		mongooseURLRe:                    nil,
		`(a)(?:b)(?<c>d)(?P<e>f)(?'g'h)`: {"", "c", "e", "g"},
		`(?<=x)(y)(?!z)[(](w)`:           {"", ""},
		`\((a)[^)]\)`:                    {""},
		`[]a](b)[^]c](d)`:                {"", ""},
		`(?i)(a)`:                        {""},
		`(?#(x(y)(b)`:                    {""},
	} {
		re, err := cachedPCREPattern(pattern, true)
		if err != nil {
			t.Errorf("compile %q: %v", pattern, err)
		} else if !slices.Equal(re.groups, want) {
			t.Errorf("pattern %q groups = %q, want %q", pattern, re.groups, want)
		}
	}
	if _, err := cachedPCREPattern(`(?#((((`, true); err == nil {
		t.Error("unterminated comment compiled")
	}
}

func TestPcreCaptureIgnoresQuotedSyntaxAndExtendedComments(t *testing.T) {
	for _, tc := range []struct {
		name, subject, pattern string
	}{
		{"quoted literal", "x(ab)c", `\Q(ab)\E(c)`},
		{"quoted class", "]c", `[\Q](\E](c)`},
		{"extended mode", "ac", "(?x)a # (comment)\n(c)"},
		{"scoped extended mode", "a#c", "(?x:a # (comment)\n)#(c)"},
		{"scoped disabling", "a#c", "(?x)a # (comment)\n(?-x:#(c))"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := pcreMatchList(t, tc.subject, tc.pattern, 1, 0)
			if got.Len() != 1 || got.Get(1).Len() != 2 {
				t.Fatalf("pcre_match = %v, want one match with two keys", got)
			}
			if capture, _ := pcreCapture(t, got.Get(1), "1"); capture != "c" {
				t.Fatalf("capture 1 = %q, want c", capture)
			}
		})
	}
}

func TestPcreReplacePreservesPatternBackslashes(t *testing.T) {
	for _, tc := range []struct{ spec, want string }{
		{`s/\\/a/`, "xay"},
		{`s/\\/\\/`, `x\y`},
	} {
		res := admitTestBuiltin("pcre_replace", newTestExecution(), []types.Value{
			types.NewStr(`x\y`), types.NewStr(tc.spec),
		})
		if res.Error != types.E_NONE || res.Val.Str() != tc.want {
			t.Errorf("pcre_replace(%q) = %v %v, want %q", tc.spec, res.Val, res.Error, tc.want)
		}
	}
}

// A (?#...) comment ends at its first ')' and holds no groups (Toast-green:
// pcre_match("ab", "(?#(x(y)(b)") has keys {"0", "1"}). Issue #1285's fuzz
// input was ]?"?(?# followed by ~3800 '(' and a closing ')': Barn counted every
// '(' as a group, and the empty match repeating to the 1000-pass limit built
// ~3.8M group entries, seconds of work before E_MAXREC.
func TestPcreCommentParensAreNotGroups(t *testing.T) {
	got := pcreMatchList(t, "ab", `(?#(x(y)(b)`, 0, 1)
	if n := got.Get(1).Len(); n != 2 {
		t.Fatalf("entry %v has %d keys, want 0 and 1", got.Get(1), n)
	}
	if match, _ := pcreCapture(t, got.Get(1), "1"); match != "b" {
		t.Fatalf("group 1 = %q, want b", match)
	}

	res := admitTestBuiltin("pcre_replace", newTestExecution(), []types.Value{
		types.NewStr("ab"), types.NewStr(`s/(?#(x(y)(b)/[$1]/`),
	})
	if res.Error != types.E_NONE || res.Val.Str() != "a[b]" {
		t.Fatalf("pcre_replace = %v %v, want a[b]", res.Val, res.Error)
	}

	pattern := `]?"?(?#` + strings.Repeat("(", 3800) + `5)`
	re, err := cachedPCREPattern(pattern, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(re.groups) != 0 {
		t.Fatalf("issue #1285 pattern has %d groups, want 0", len(re.groups))
	}
	res = admitTestBuiltin("pcre_match", newTestExecution(), []types.Value{
		types.NewStr("0mmmmmY0bS"), types.NewStr(pattern), types.NewInt(0),
	})
	if res.Error != types.E_MAXREC {
		t.Fatalf("issue #1285 pattern = %v %v, want E_MAXREC", res.Val, res.Error)
	}
}

// Positions are 1-based character positions. Barn strings count code points,
// deliberately unlike Toast's byte positions.
func TestPcreMatchPositionsAreCharacterPositions(t *testing.T) {
	got := pcreMatchList(t, "héllo wörld", `w\S+`, 0, 0)
	match, pos := pcreCapture(t, got.Get(1), "0")
	if match != "wörld" || !reflect.DeepEqual(pos, []int64{7, 11}) {
		t.Fatalf("got %q at %v", match, pos)
	}
}

func TestPcreReplaceLookbehind(t *testing.T) {
	res := admitTestBuiltin("pcre_replace", newTestExecution(), []types.Value{
		types.NewStr("price: $42"), types.NewStr(`s/(?<=\$)\d+/99/`),
	})
	if res.Error != types.E_NONE || res.Val.Str() != "price: $99" {
		t.Fatalf("got %v %v", res.Error, res.Val)
	}
}

// Toast's pcre_replace expands templates with pcrs (src/dependencies/pcrs.c:
// 309-371): only $N, $&, $+, $` and $' are references; "$_", "$$" and "${n}"
// stay literal, and $N above the capture count is a compile error. Values
// below are WSL Toast's results; "$_" was regexp2's whole-input reference,
// which made issue #859's empty-match replace build gigabytes.
func TestPcreReplaceTemplateIsPcrs(t *testing.T) {
	for _, tc := range []struct{ subject, spec, want string }{
		{"abc", "s/b/[$_]/g", "a[$_]c"},
		{"ab", "s/|/<$_>/g", "<$_>a<$_>b<$_>"},
		{"abc", "s/b/[$&|$$|${x}|$0]/g", "a[b|$$|${x}|b]c"},
		{"xbx", "s/(?<n>b)/${n}/g", "x${n}x"},
		{"xbx", "s/(b)/a$/g", "xa$x"},
		{"xbcx", "s/(?<n>b)(c)/$2$1$+/", "xcbcx"},
	} {
		res := admitTestBuiltin("pcre_replace", newTestExecution(), []types.Value{
			types.NewStr(tc.subject), types.NewStr(tc.spec),
		})
		if res.Error != types.E_NONE || res.Val.Str() != tc.want {
			t.Errorf("pcre_replace(%q, %q) = %v %v, want %q", tc.subject, tc.spec, res.Error, res.Val, tc.want)
		}
	}
	for _, spec := range []string{"s/(b)/$9/", "s/(b)/$10/", "s/b/" + strings.Repeat("$&", 33) + "/"} {
		res := admitTestBuiltin("pcre_replace", newTestExecution(), []types.Value{
			types.NewStr("xbx"), types.NewStr(spec),
		})
		if res.Error != types.E_INVARG {
			t.Errorf("pcre_replace(\"xbx\", %q) = %v %v, want E_INVARG", spec, res.Error, res.Val)
		}
	}
}

// TestPcreMatchDigitEscapes pins PCRE2 10.42's reading of \ followed by
// digits (pcre2_compile.c read_number, MAX_GROUP_NUMBER 65535), each result
// checked against Toast (#1995). A digit run above 65535 is not a group
// number: after it \8 and \9 are the literal digit, and other digits start an
// octal escape of at most three digits, which must not exceed \377. regexp2
// read every run as a group number, so Barn raised E_INVARG for
// pcre_match("", "#2[map]\\\9223372036854775807") where Toast returned {}.
func TestPcreMatchDigitEscapes(t *testing.T) {
	matches := []struct{ subject, pattern, match string }{
		{"a9223372036854775807b", `a\9223372036854775807b`, "a9223372036854775807b"},
		{`#2[map]\9223372036854775807`, `#2\[map\]\\\9223372036854775807`, `#2[map]\9223372036854775807`},
		{"G7777", `\1077777`, "G7777"},
		{"\"94967296", `\4294967296`, "\"94967296"},
		{"@000", `\100000`, "@000"},
		{"xS4", `x\1234`, "xS4"},
		{"aa", `(a)\1`, "aa"},
	}
	for _, tc := range matches {
		got := pcreMatchList(t, tc.subject, tc.pattern, 1, 1)
		if got.Len() != 1 {
			t.Fatalf("pcre_match(%q, %q) = %v, want one match", tc.subject, tc.pattern, got)
		}
		if match, _ := pcreCapture(t, got.Get(1), "0"); match != tc.match {
			t.Fatalf("pcre_match(%q, %q) matched %q, want %q", tc.subject, tc.pattern, match, tc.match)
		}
	}
	for _, pattern := range []string{`\65536`, `\65535`, `x\407`} {
		res := admitTestBuiltin("pcre_match", newTestExecution(), []types.Value{types.NewStr("x"), types.NewStr(pattern)})
		if res.Error != types.E_INVARG {
			t.Fatalf("pcre_match(\"x\", %q) = %v, want E_INVARG", pattern, res)
		}
	}
	// The fuzz program's subject is empty, which Toast answers with {} once
	// the pattern compiles.
	res := admitTestBuiltin("pcre_match", newTestExecution(), []types.Value{
		types.NewStr(""), types.NewStr(`#2[map]\\\9223372036854775807`), types.NewInt(1), types.NewInt(69),
	})
	if !res.IsNormal() || res.Val.Len() != 0 {
		t.Fatalf("pcre_match(\"\", ...) = %v, want {}", res)
	}
}
