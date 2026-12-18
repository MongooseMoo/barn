package builtins

import (
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestCryptDES(t *testing.T) {
	// Both Unix (via libcrypt) and Windows (via github.com/digitive/crypt)
	// should produce the same traditional DES crypt(3) hash for a given
	// password and salt. Test against a known good value from ToastStunt.
	result, err := cryptDES("foobar", "SA")
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	expected := "SAEmC5UwrAl2A"
	if result != expected {
		t.Errorf("crypt('foobar', 'SA') = %q, expected %q", result, expected)
	}
}

// TestCryptGlibcKnownAnswers proves that Barn's md5crypt ($1$), sha256crypt
// ($5$) and sha512crypt ($6$) reproduce the EXACT output of glibc crypt(3) /
// ToastStunt (which delegates to glibc, toaststunt/src/crypto.cc:373).
//
// Vectors are the published known-answer tests from Ulrich Drepper's SHA-crypt
// specification (http://www.akkadia.org/drepper/SHA-crypt.txt) and Poul-Henning
// Kamp's md5crypt, as carried verbatim in the reference pure-Go implementation
// github.com/GehirnInc/crypt ({sha256,sha512,md5}_crypt/*_test.go).  Exact
// reproduction means Barn-generated hashes verify against any real password
// database produced by glibc/Toast.
func TestCryptGlibcKnownAnswers(t *testing.T) {
	type kat struct {
		name     string
		fn       func(password, salt string) (string, error)
		password string
		salt     string
		want     string
	}
	cases := []kat{
		// sha256crypt — Drepper SHA-crypt.txt vectors.
		{"sha256-default", cryptSHA256, "Hello world!", "$5$saltstring",
			"$5$saltstring$5B8vYYiY.CVt1RlTTf8KbXBH3hsxY/GNooZaBBGWEc5"},
		{"sha256-rounds10000", cryptSHA256, "Hello world!", "$5$rounds=10000$saltstringsaltstring",
			"$5$rounds=10000$saltstringsaltst$3xv.VbSHBb41AL9AvLeujZkZRBAwqFMz2.opqey6IcA"},
		{"sha256-rounds5000-longsalt", cryptSHA256, "This is just a test", "$5$rounds=5000$toolongsaltstring",
			"$5$rounds=5000$toolongsaltstrin$Un/5jzAHMgOGZ5.mWJpuVolil07guHPvOW8mGRcvxa5"},
		// sha512crypt — Drepper SHA-crypt.txt vectors.
		{"sha512-default", cryptSHA512, "Hello world!", "$6$saltstring",
			"$6$saltstring$svn8UoSVapNtMuq1ukKS4tPQd8iKwSMHWjl/O817G3uBnIFNjnQJuesI68u4OTLiBFdcbYEdFCoEOfaS35inz1"},
		{"sha512-rounds10000", cryptSHA512, "Hello world!", "$6$rounds=10000$saltstringsaltstring",
			"$6$rounds=10000$saltstringsaltst$OW1/O6BYHV6BcXZu8QVeXbDWra3Oeqh0sbHbbMCVNSnCM/UrjmM0Dp8vOuZeHBy/YTBmSK6H9qs/y3RnOaw5v."},
		// md5crypt — Poul-Henning Kamp / glibc "$1$" vectors.
		{"md5-emptysalt", cryptMD5, "abcdefghijk", "$1$$",
			"$1$$pL/BYSxMXs.jVuSV1lynn1"},
		{"md5-deadbeef", cryptMD5, "password", "$1$deadbeef$",
			"$1$deadbeef$Q7g0UO4hRC0mgQUQ/qkjZ0"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var got string
			var err error
			allocs := testing.AllocsPerRun(2, func() {
				got, err = c.fn(c.password, c.salt)
			})
			// Even the shortest vector has 1000 rounds. Allow setup and
			// formatting overhead, but no allocation per digest round.
			t.Logf("%.0f allocations", allocs)
			if allocs >= 1000 {
				t.Errorf("digest rounds allocated %.0f times", allocs)
			}
			if err != nil {
				t.Fatalf("%s: unexpected error: %v", c.name, err)
			}
			if got != c.want {
				t.Errorf("crypt(%q, %q) =\n  got  %q\n  want %q\n(glibc/Toast parity broken)",
					c.password, c.salt, got, c.want)
			}
		})
	}
}

// TestCryptRoundsHonored proves rounds= actually changes the computation (not a
// silent 1000 cap) and that the emitted prefix advertises the real round count.
func TestCryptRoundsHonored(t *testing.T) {
	a, err := cryptSHA256("testpassword", "$5$rounds=5000$testsalt")
	if err != nil {
		t.Fatal(err)
	}
	b, err := cryptSHA256("testpassword", "$5$rounds=2000$testsalt")
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatalf("rounds=5000 and rounds=2000 produced identical output %q", a)
	}
	if got := "$5$rounds=5000$testsalt$"; len(a) < len(got) || a[:len(got)] != got {
		t.Errorf("rounds=5000 output prefix = %q, want it to begin %q", a, got)
	}
}

func TestValueDigestsUsePublicAnonymousLiteral(t *testing.T) {
	ctx := newTestExecution()
	for _, anon := range []types.Value{types.NewAnon(12), types.NewAnon(13)} {
		for _, tc := range []struct {
			value   types.Value
			literal string
		}{
			{anon, `*anonymous*`},
			{types.NewMap([][2]types.Value{{types.NewStr("group"), types.NewList([]types.Value{anon})}}), `["group" -> {*anonymous*}]`},
		} {
			for _, operation := range []struct {
				value, text string
				options     []types.Value
			}{
				{"value_hash", "string_hash", nil},
				{"value_hmac", "string_hmac", []types.Value{types.NewStr("key")}},
			} {
				got := admitTestBuiltin(operation.value, ctx, append([]types.Value{tc.value}, operation.options...))
				want := admitTestBuiltin(operation.text, ctx, append([]types.Value{types.NewStr(tc.literal)}, operation.options...))
				if got.IsError() || want.IsError() || !got.Val.Identical(want.Val) {
					t.Errorf("%s differs from public literal %s", operation.value, tc.literal)
				}
			}
		}
	}
}

func TestValueDigestLiteralQuota(t *testing.T) {
	for _, tc := range []struct {
		name  string
		args  []types.Value
		limit int
		want  types.ErrorCode
	}{
		{"value_hash", []types.Value{types.NewStr("x")}, 3, types.E_NONE},
		{"value_hmac", []types.Value{types.NewStr("x"), types.NewStr("key")}, 3, types.E_NONE},
		{"value_hash", []types.Value{types.NewStr("x"), types.NewStr("unknown")}, 2, types.E_QUOTA},
		{"value_hmac", []types.Value{types.NewStr("x"), types.NewStr("~X0")}, 2, types.E_QUOTA},
	} {
		ctx := newTestExecution()
		ctx.PendingEffects = []task.PendingEffect{{
			Kind:          task.PendingEffectServerOptions,
			ServerOptions: &task.PendingServerOptions{MaxStringConcat: tc.limit, MaxConcatCatchable: true},
		}}
		if got := admitTestBuiltin(tc.name, ctx, tc.args); got.Error != tc.want {
			t.Errorf("%s with limit %d got %v, want %v", tc.name, tc.limit, got.Error, tc.want)
		}
	}
}

// Toast's hash and HMAC builtins reject an empty algorithm name with E_INVARG
// instead of falling back to SHA-256 (issue #935).
func TestHashAndHMACRejectEmptyAlgorithm(t *testing.T) {
	tests := []struct {
		name string
		args []types.Value
	}{
		{"string_hash", []types.Value{types.NewStr("x"), types.NewStr("")}},
		{"binary_hash", []types.Value{types.NewStr("\"%%"), types.NewStr(""), types.NewInt(0)}},
		{"value_hash", []types.Value{types.NewInt(1), types.NewStr(""), types.NewInt(1)}},
		{"string_hmac", []types.Value{types.NewStr("x"), types.NewStr("k"), types.NewStr("")}},
		{"binary_hmac", []types.Value{types.NewStr("x"), types.NewStr("k"), types.NewStr("")}},
		{"value_hmac", []types.Value{types.NewStr("x"), types.NewStr("k"), types.NewStr("")}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result := admitTestBuiltin(test.name, newTestExecution(), test.args)
			if !result.IsError() || result.Error != types.E_INVARG {
				t.Fatalf("%s with empty algorithm = %+v, want E_INVARG", test.name, result)
			}
		})
	}
}

func TestCryptoDigestFormattingAndErrors(t *testing.T) {
	const hexDigest = "BA7816BF8F01CFEA414140DE5DAE2223B00361A396177A9CB410FF61F20015AD"
	const binaryDigest = "~BA~78~16~BF~8F~01~CF~EA~41~41~40~DE~5D~AE~22~23~B0~03~61~A3~96~17~7A~9C~B4~10~FF~61~F2~00~15~AD"
	ctx := newTestExecution()
	tests := []struct {
		name string
		args []types.Value
		want string
		err  types.ErrorCode
	}{
		{"string_hash", []types.Value{types.NewStr("abc"), types.NewStr("sHa256")}, hexDigest, types.E_NONE},
		{"binary_hash", []types.Value{types.NewStr("a~62c"), types.NewStr("SHA256"), types.NewInt(1)}, binaryDigest, types.E_NONE},
		{"string_hash", []types.Value{types.NewStr("abc"), types.NewStr("ſHA256")}, "", types.E_INVARG},
		{"string_hmac", []types.Value{types.NewStr("a~00b"), types.NewStr("~6bey")}, "AF3B2348870A13B9FED3F4C0A9C30B1E95356EF285374AB682FFE24970B689E6", types.E_NONE},
		{"binary_hmac", []types.Value{types.NewStr("~X0"), types.NewStr("key"), types.NewInt(1)}, "", types.E_TYPE},
		{"binary_hmac", []types.Value{types.NewStr("~X0"), types.NewStr("key"), types.NewStr("SHA256")}, "", types.E_INVARG},
		{"string_hmac", []types.Value{types.NewStr("abc"), types.NewStr("~F"), types.NewStr("SHA256")}, "", types.E_INVARG},
		{"binary_hash", []types.Value{types.NewStr("~F"), types.NewInt(1)}, "", types.E_TYPE},
	}
	for _, test := range tests {
		result := admitTestBuiltin(test.name, ctx, test.args)
		if result.Error != test.err || (test.err == types.E_NONE && result.Val.Str() != test.want) {
			t.Errorf("%s%v returned %v/error %v, want %q/error %v", test.name, test.args, result.Val, result.Error, test.want, test.err)
		}
	}
}

func BenchmarkCryptoBuiltins(b *testing.B) {
	plain := types.NewStr("The quick brown fox jumps over the lazy dog")
	escaped := types.NewStr("abc~00def~FFghi~09jkl~0Amnopqrstuvwxyz")
	sha := types.NewStr("SHA256")
	ctx := newTestExecution()
	workloads := []struct {
		name string
		call func(*Execution, []types.Value) types.Result
		args []types.Value
	}{
		{"StringHashSHA256", builtinStringHash, []types.Value{plain, sha}},
		{"StringHashMD5", builtinStringHash, []types.Value{plain, types.NewStr("MD5")}},
		{"BinaryHash", builtinBinaryHash, []types.Value{escaped, sha}},
		{"StringHmac", builtinStringHmac, []types.Value{plain, types.NewStr("key"), sha}},
		{"BinaryHmac", builtinBinaryHmac, []types.Value{escaped, types.NewStr("key~00"), sha}},
		{"DecodeFull", builtinDecodeBinary, []types.Value{escaped, types.NewInt(1)}},
		{"DecodeGrouped", builtinDecodeBinary, []types.Value{escaped}},
		{"StringHashDefault", builtinStringHash, []types.Value{plain}},
		{"BinaryHashDefault", builtinBinaryHash, []types.Value{plain}},
		{"StringHmacDefault", builtinStringHmac, []types.Value{plain, types.NewStr("key")}},
		{"BinaryHmacDefault", builtinBinaryHmac, []types.Value{plain, types.NewStr("key")}},
		{"SaltMD5", builtinSalt, []types.Value{types.NewStr("$1$"), types.NewStr("abcdefgh")}},
		{"CryptDES", builtinCrypt, []types.Value{types.NewStr("password"), types.NewStr("ab")}},
	}
	for _, workload := range workloads {
		b.Run(workload.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if result := workload.call(ctx, workload.args); result.IsError() {
					b.Fatalf("builtin failed: %v", result)
				}
			}
		})
	}
}

func TestHashAndHMACResultsIgnoreStringConcatLimit(t *testing.T) {
	ctx := newTestExecution()
	ctx.PendingEffects = []task.PendingEffect{{
		Kind: task.PendingEffectServerOptions,
		ServerOptions: &task.PendingServerOptions{
			MaxStringConcat: 1,
		},
	}}

	tests := []struct {
		name       string
		builtin    func(*Execution, []types.Value) types.Result
		args       []types.Value
		wantLength int
	}{
		{"string_hash", builtinStringHash, []types.Value{types.NewStr("x"), types.NewStr("sha512"), types.NewInt(1)}, 192},
		{"binary_hash", builtinBinaryHash, []types.Value{types.NewStr("x"), types.NewStr("sha512"), types.NewInt(1)}, 192},
		{"value_hash", builtinValueHash, []types.Value{types.NewInt(1), types.NewStr("sha512"), types.NewInt(1)}, 192},
		{"string_hmac", builtinStringHmac, []types.Value{types.NewStr("x"), types.NewStr("~78"), types.NewStr("sha256"), types.NewInt(1)}, 96},
		{"binary_hmac", builtinBinaryHmac, []types.Value{types.NewStr("x"), types.NewStr("~78"), types.NewStr("sha256"), types.NewInt(1)}, 96},
		{"value_hmac", builtinValueHmac, []types.Value{types.NewInt(1), types.NewStr("~78"), types.NewStr("sha256"), types.NewInt(1)}, 96},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result := test.builtin(ctx, test.args)
			if result.IsError() {
				t.Fatalf("result with max_string_concat=1 failed: %+v", result)
			}
			if got := len(result.Val.Str()); got != test.wantLength {
				t.Fatalf("result length = %d, want %d", got, test.wantLength)
			}
		})
	}
}

func TestDecodeBinaryFullyNumericUsesPendingListValueByteLimit(t *testing.T) {
	ctx := newTestExecution()
	decoded := types.NewList([]types.Value{types.NewInt(120), types.NewInt(120)})
	ctx.PendingEffects = []task.PendingEffect{{
		Kind: task.PendingEffectServerOptions,
		ServerOptions: &task.PendingServerOptions{
			MaxListValueBytes:  ValueBytes(decoded) - 1,
			MaxConcatCatchable: true,
		},
	}}

	result := admitTestBuiltin("decode_binary", ctx, []types.Value{types.NewStr("xx"), types.NewInt(1)})
	if result.Flow != types.FlowException || result.Error != types.E_QUOTA {
		t.Fatalf("fully numeric decode over pending byte limit = flow %v error %v value %v, want E_QUOTA", result.Flow, result.Error, result.Val)
	}
}

func TestDecodeBinaryGroupedUsesPendingListValueByteLimit(t *testing.T) {
	ctx := newTestExecution()
	decoded := types.NewList([]types.Value{types.NewStr("xx")})
	ctx.PendingEffects = []task.PendingEffect{{
		Kind: task.PendingEffectServerOptions,
		ServerOptions: &task.PendingServerOptions{
			MaxListValueBytes:  ValueBytes(decoded) - 1,
			MaxConcatCatchable: true,
		},
	}}

	result := admitTestBuiltin("decode_binary", ctx, []types.Value{types.NewStr("xx")})
	if result.Flow != types.FlowException || result.Error != types.E_QUOTA {
		t.Fatalf("grouped decode over pending byte limit = flow %v error %v value %v, want E_QUOTA", result.Flow, result.Error, result.Val)
	}
}

func TestDecodeURLSafeBase64FinalBlock(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  string
	}{
		{"YWJjZ", "abc"},
		{"YWJjZ=", "abce"},
		{"YWJj==", "abcm"},
	} {
		result := admitTestBuiltin("decode_base64", newTestExecution(), []types.Value{types.NewStr(tc.input), types.NewInt(1)})
		if result.IsError() || result.Val.Type() != types.TYPE_STR || result.Val.Str() != tc.want {
			t.Errorf("decode_base64(%q, 1) = %+v, want %q", tc.input, result, tc.want)
		}
	}
}

// Toast base64.cc: decode_base64 refuses (len / 4) * 3 past max_string_concat
// + 1 with make_space_pack(), E_QUOTA when max_concat_catchable is true.
func TestDecodeBase64UsesStringLimit(t *testing.T) {
	input := types.NewStr(strings.Repeat("QUFB", 400)) // decodes to 1200 bytes
	for _, tc := range []struct {
		limit int
		want  types.ErrorCode
	}{{1100, types.E_QUOTA}, {1199, types.E_NONE}} {
		ctx := newTestExecution()
		ctx.PendingEffects = []task.PendingEffect{{
			Kind:          task.PendingEffectServerOptions,
			ServerOptions: &task.PendingServerOptions{MaxStringConcat: tc.limit, MaxConcatCatchable: true},
		}}
		result := admitTestBuiltin("decode_base64", ctx, []types.Value{input})
		if tc.want == types.E_NONE && result.Flow == types.FlowException {
			t.Fatalf("limit %d: decode_base64 raised %s", tc.limit, result.Error)
		}
		if tc.want != types.E_NONE && (result.Flow != types.FlowException || result.Error != tc.want) {
			t.Fatalf("limit %d: decode_base64 = %+v, want %s", tc.limit, result, tc.want)
		}
	}
}
