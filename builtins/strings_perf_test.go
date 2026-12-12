package builtins

import (
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// stringBenchSubject is about 10 KB of mixed-case ASCII text.
var stringBenchSubject = strings.Repeat("The Quick Brown Fox Jumps Over The Lazy Dog. ", 220)

// stringBenchUnicodeSubject is the same text with a multibyte character in each
// sentence, so it takes the character path.
var stringBenchUnicodeSubject = strings.Repeat("The Quick Brown Fox Jumps Over The Lazy Dög. ", 220)

func benchStringBuiltin(b *testing.B, fn func(*Execution, []types.Value) types.Result, args ...types.Value) {
	ctx := newStrsubLimitExecution(defaultMaxStringConcat)
	b.ReportAllocs()
	for b.Loop() {
		if result := fn(ctx, args); result.IsError() {
			b.Fatalf("builtin returned %s", result.Error)
		}
	}
}

func BenchmarkStrtr(b *testing.B) {
	for _, subject := range []struct{ name, s string }{{"ascii", stringBenchSubject}, {"unicode", stringBenchUnicodeSubject}} {
		for _, mode := range []struct {
			name string
			cm   int64
		}{{"case_sensitive", 1}, {"case_insensitive", 0}} {
			b.Run(subject.name+"/"+mode.name, func(b *testing.B) {
				benchStringBuiltin(b, builtinStrtr, types.NewStr(subject.s), types.NewStr("abcdefghijklm"), types.NewStr("NOPQRSTUVWXYZ"), types.NewInt(mode.cm))
			})
		}
	}
}

func BenchmarkIndex(b *testing.B) {
	for _, subject := range []struct{ name, s string }{{"ascii", stringBenchSubject}, {"unicode", stringBenchUnicodeSubject}} {
		for _, mode := range []struct {
			name string
			cm   int64
		}{{"case_sensitive", 1}, {"case_insensitive", 0}} {
			b.Run("index/"+subject.name+"/"+mode.name, func(b *testing.B) {
				benchStringBuiltin(b, builtinIndex, types.NewStr(subject.s), types.NewStr("lazy cat"), types.NewInt(mode.cm))
			})
			b.Run("rindex/"+subject.name+"/"+mode.name, func(b *testing.B) {
				benchStringBuiltin(b, builtinRindex, types.NewStr(subject.s), types.NewStr("quick cat"), types.NewInt(mode.cm))
			})
			// The last sentence's first word: a match near the end.
			b.Run("rindex_hit/"+subject.name+"/"+mode.name, func(b *testing.B) {
				benchStringBuiltin(b, builtinRindex, types.NewStr(subject.s), types.NewStr("The"), types.NewInt(mode.cm))
			})
		}
	}
}

func BenchmarkRindexUnicodeSharedPrefix(b *testing.B) {
	// A real match at the end, with a long matching prefix at earlier starts.
	subject := types.NewStr(strings.Repeat("é", 4096) + "x")
	needle := types.NewStr(strings.Repeat("é", 128) + "x")
	benchStringBuiltin(b, builtinRindex, subject, needle, types.NewInt(1))
}

func BenchmarkStrsubUnicode(b *testing.B) {
	for _, mode := range strsubCaseModes {
		b.Run(mode.name, func(b *testing.B) {
			benchStringBuiltin(b, builtinStrsub, strsubArgs(strings.Repeat("the quick brown fox jumps over the lazy dög ", 24), "the", "that", mode.caseMatters)...)
		})
	}
}

func BenchmarkMatchResult(b *testing.B) {
	subject := types.NewStr("look at the red ball")
	b.Run("match", func(b *testing.B) {
		benchStringBuiltin(b, builtinMatch, subject, types.NewStr("at %(the%) "))
	})
	b.Run("rmatch", func(b *testing.B) {
		benchStringBuiltin(b, builtinRmatch, subject, types.NewStr("%(e%)"))
	})
	b.Run("match_none", func(b *testing.B) {
		benchStringBuiltin(b, builtinMatch, subject, types.NewStr("xyz"))
	})
	subject = types.NewStr("The quick brown fox 123 jumps over the lazy dog.")
	b.Run("match_two_captures", func(b *testing.B) {
		benchStringBuiltin(b, builtinMatch, subject, types.NewStr("brown %([a-z]+%) %([0-9]+%)"))
	})
	b.Run("rmatch_digit_capture", func(b *testing.B) {
		benchStringBuiltin(b, builtinRmatch, subject, types.NewStr("%([0-9]+%)"))
	})
}

func BenchmarkStringBuiltinWork(b *testing.B) {
	b.Run("strtr_unicode_long_mapping", func(b *testing.B) {
		benchStringBuiltin(b, builtinStrtr, types.NewStr(stringBenchUnicodeSubject),
			types.NewStr("abcdefghijklmnopqrstuvwxyzäöü"), types.NewStr("ABCDEFGHIJKLMNOPQRSTUVWXYZÄÖÜ"))
	})
	b.Run("strsub_mixed_case", func(b *testing.B) {
		benchStringBuiltin(b, builtinStrsub, strsubArgs(stringBenchUnicodeSubject, "dog", "cat", false)...)
	})
	b.Run("reverse_ascii", func(b *testing.B) {
		benchStringBuiltin(b, builtinReverse, types.NewStr(stringBenchSubject))
	})
	b.Run("reverse_unicode", func(b *testing.B) {
		benchStringBuiltin(b, builtinReverse, types.NewStr(stringBenchUnicodeSubject))
	})
	b.Run("natural_equal_digits", func(b *testing.B) {
		digits := strings.Repeat("1234567890", 8)
		a, z := "report-"+digits+"-a", "report-"+digits+"-z"
		b.ReportAllocs()
		for b.Loop() {
			if strnatcasecmp(a, z) >= 0 {
				b.Fatal("natural comparison returned incorrect order")
			}
		}
	})
}

func BenchmarkStringNoMatchAndSplit(b *testing.B) {
	b.Run("strsub_ascii_no_match", func(b *testing.B) {
		benchStringBuiltin(b, builtinStrsub, strsubArgs(stringBenchSubject, "cat", "dog", false)...)
	})
	b.Run("strsub_unicode_no_match", func(b *testing.B) {
		benchStringBuiltin(b, builtinStrsub, strsubArgs(stringBenchUnicodeSubject, "cat", "dog", false)...)
	})
	b.Run("strtr_ascii_no_match", func(b *testing.B) {
		benchStringBuiltin(b, builtinStrtr, strArgs(stringBenchSubject, "0123456789", "ABCDEFGHIJ")...)
	})
	b.Run("explode_words", func(b *testing.B) {
		benchStringBuiltin(b, builtinExplode, strArgs(stringBenchSubject, " ")...)
	})
}
