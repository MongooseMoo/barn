package builtins

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

var simplexBenchmarkResult types.Result

func BenchmarkSimplexNoise3D(b *testing.B) {
	args := []types.Value{types.NewList([]types.Value{
		types.NewFloat(0.1), types.NewFloat(0.2), types.NewFloat(0.3),
	})}
	b.ReportAllocs()
	for b.Loop() {
		simplexBenchmarkResult = builtinSimplexNoise(nil, args)
	}
}

func TestChrReturnsRawByteString(t *testing.T) {
	ctx := newTestExecution()
	setProgrammerWizard(ctx.Context, true)

	res := builtinChr(ctx, []types.Value{types.NewInt(200)})
	if res.IsError() {
		t.Fatalf("chr(200) failed: %v", res.Error)
	}
	if res.Val.Type() != types.TYPE_STR {
		t.Fatalf("chr(200) = %T, want StrValue", res.Val)
	}
	if got := res.Val.Str(); got != string([]byte{200}) {
		t.Fatalf("chr(200) raw value = %#v, want one byte C8", []byte(got))
	}
	if got := res.Val.Len(); got != 1 {
		t.Fatalf("chr(200) length = %d, want 1", got)
	}

	encoded := builtinEncodeBinary(ctx, []types.Value{res.Val})
	if encoded.IsError() {
		t.Fatalf("encode_binary(chr(200)) failed: %v", encoded.Error)
	}
	if encoded.Val.Type() != types.TYPE_STR {
		t.Fatalf("encode_binary(chr(200)) = %T, want StrValue", encoded.Val)
	}
	if got := encoded.Val.Str(); got != "~C8" {
		t.Fatalf("encode_binary(chr(200)) = %q, want ~C8", got)
	}
}

func TestChrAcceptsToastVariadicArity(t *testing.T) {
	ctx := newTestExecution()
	setProgrammerWizard(ctx.Context, true)

	tests := []struct {
		name string
		args []types.Value
		want string
	}{
		{name: "no arguments", want: ""},
		{
			name: "multiple arguments",
			args: []types.Value{types.NewInt('a'), types.NewStr("bc")},
			want: "abc",
		},
		{
			name: "nested list",
			args: []types.Value{types.NewList([]types.Value{
				types.NewInt('a'),
				types.NewList([]types.Value{types.NewInt('b'), types.NewStr("c")}),
			})},
			want: "abc",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			res := builtinChr(ctx, test.args)
			if res.IsError() {
				t.Fatalf("builtinChr() failed: %v", res.Error)
			}
			if got := res.Val.Str(); got != test.want {
				t.Fatalf("builtinChr() = %q, want %q", got, test.want)
			}
		})
	}
}
