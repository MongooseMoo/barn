package builtins

import (
	"testing"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// valueBuiltinCases mirrors the per-builtin loops in
// experiments/2026-12-18-builtin-bench-vs-toast/corpus.txt.
func valueBuiltinCases() map[string][]types.Value {
	intList := func(n int, f func(int) int64) types.Value {
		values := make([]types.Value, n)
		for i := range values {
			values[i] = types.NewInt(f(i + 1))
		}
		return types.NewList(values)
	}
	// The corpus builds l with l = {@l, j}, so it is an appended list that
	// owns its append frontier.
	l := types.NewEmptyList()
	for j := 1; j <= 100; j++ {
		l = l.Append(types.NewInt(int64(j)))
	}
	mod := intList(100, func(i int) int64 { return int64(i % 10) })
	fox := types.NewStr("The quick brown fox jumps over the lazy dog")
	m := types.NewEmptyMap()
	for j := 1; j <= 50; j++ {
		m = m.MapSet(types.NewStr(itoaBench(j)), types.NewInt(int64(j)))
	}
	pair := func(a, b int64) types.Value { return types.NewList([]types.Value{types.NewInt(a), types.NewInt(b)}) }
	subs := types.NewList([]types.Value{pair(1, 3), pair(5, 7), pair(0, -1), pair(0, -1), pair(0, -1), pair(0, -1), pair(0, -1), pair(0, -1), pair(0, -1)})
	f3 := func(a, b, c float64) types.Value {
		return types.NewList([]types.Value{types.NewFloat(a), types.NewFloat(b), types.NewFloat(c)})
	}
	jm := types.NewEmptyMap().MapSet(types.NewStr("a"), intList(3, func(i int) int64 { return int64(i) })).MapSet(types.NewStr("b"), types.NewStr("str"))
	return map[string][]types.Value{
		"typeof":           {types.NewInt(1)},
		"equal":            {l, l},
		"reverse":          {l},
		"listappend":       {l, types.NewInt(5)},
		"decode_binary":    {types.NewStr("abc~0Adef~7Fghi")},
		"match":            {fox, types.NewStr("b%(r..%)n")},
		"parse_json":       {types.NewStr("{\"a\": [1, 2, 3], \"b\": \"str\"}")},
		"substitute":       {types.NewStr("%1-%2"), types.NewList([]types.Value{types.NewInt(1), types.NewInt(11), subs, types.NewStr("abcdefghijk")})},
		"length":           {fox},
		"generate_json":    {jm},
		"strtr":            {fox, types.NewStr("abc"), types.NewStr("xyz")},
		"all_members":      {types.NewInt(5), mod},
		"maphaskey":        {m, types.NewStr("25")},
		"tofloat":          {types.NewStr("123.45")},
		"rindex":           {fox, types.NewStr("o")},
		"setadd":           {l, types.NewInt(101)},
		"value_bytes":      {l},
		"url_decode":       {types.NewStr("a%20b%26c%3Dd")},
		"url_encode":       {types.NewStr("a b&c=d/e?f")},
		"rmatch":           {fox, types.NewStr("o")},
		"listdelete":       {l, types.NewInt(3)},
		"strcmp":           {fox, types.NewStr("The quick")},
		"simplex_noise":    {types.NewList([]types.Value{types.NewFloat(0.5), types.NewFloat(0.25)})},
		"distance":         {f3(1, 2, 3), f3(4, 5, 6)},
		"relative_heading": {f3(1, 2, 3), f3(4, 5, 6)},
	}
}

func itoaBench(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

func BenchmarkValueBuiltins(b *testing.B) {
	for name, args := range valueBuiltinCases() {
		b.Run(name, func(b *testing.B) {
			s := NewSession(NewRegistry(), NoHost())
			defer s.Close()
			ctx := s.NewExecution(&task.Context{}, nil)
			ctx.RuntimeOptions.OutboundNetwork = true // for url_encode and url_decode
			id, ok := s.Registry().GetID(name)
			if !ok {
				b.Fatalf("no builtin %s", name)
			}
			if r := s.CallByIDWithExecution(id, ctx, args); r.IsError() {
				b.Fatalf("%s: %v", name, r)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				s.CallByIDWithExecution(id, ctx, args)
			}
		})
	}
}
