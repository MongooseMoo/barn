package command

import (
	"slices"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/preposition"
)

func TestParseCommandWordAndPrepositionOrder(t *testing.T) {
	for _, tc := range []struct {
		input, verb, argstr, dobj, prepAlias, iobj string
		words, args                                []string
		prep                                       preposition.Spec
	}{
		{`  put "red ball" IN FRONT OF box with lid`, "put", `"red ball" IN FRONT OF box with lid`, "red ball", "IN FRONT OF", "box with lid",
			[]string{"put", "red ball", "IN", "FRONT", "OF", "box", "with", "lid"}, []string{"red ball", "IN", "FRONT", "OF", "box", "with", "lid"}, preposition.InFrontOf},
		{`take bag off of shelf`, "take", "bag off of shelf", "bag", "off", "of shelf",
			[]string{"take", "bag", "off", "of", "shelf"}, []string{"bag", "off", "of", "shelf"}, preposition.Off},
		{`a\ b\ c d`, "a b c", "d", "d", "", "",
			[]string{"a b c", "d"}, []string{"d"}, preposition.None},
		{`a"  " c`, "a  ", "c", "c", "", "",
			[]string{"a  ", "c"}, []string{"c"}, preposition.None},
		{`  a" b"   "red ball" using x\ y`, "a b", `"red ball" using x\ y`, "red ball", "using", "x y",
			[]string{"a b", "red ball", "using", "x y"}, []string{"red ball", "using", "x y"}, preposition.With},
		{`  "hello\ world`, "say", `hello\ world`, "hello world", "", "",
			[]string{"hello world"}, []string{"hello world"}, preposition.None},
		{`:waves`, "emote", "waves", "waves", "", "",
			[]string{":waves"}, []string{"waves"}, preposition.None},
		{`; 2 + 2`, "eval", " 2 + 2", "2 + 2", "", "",
			[]string{";", "2", "+", "2"}, []string{"2", "+", "2"}, preposition.None},
		{"look à Å \"\" \\tail\\", "look", "à Å \"\" \\tail\\", "à Å  tail", "", "",
			[]string{"look", "à", "Å", "", "tail"}, []string{"à", "Å", "", "tail"}, preposition.None},
		{"look one\ttwo", "look", "one\ttwo", "one\ttwo", "", "",
			[]string{"look", "one\ttwo"}, []string{"one\ttwo"}, preposition.None},
		{`:  `, "emote", "  ", "", "", "", []string{":"}, nil, preposition.None},
	} {
		t.Run(tc.input, func(t *testing.T) {
			got := ParseCommand(tc.input)
			if got.Verb != tc.verb || got.Argstr != tc.argstr || got.Dobjstr != tc.dobj ||
				got.Prep != tc.prep || got.Prepstr != tc.prepAlias || got.Iobjstr != tc.iobj ||
				!slices.Equal(got.Words, tc.words) || !slices.Equal(got.Args, tc.args) {
				t.Fatalf("ParseCommand(%q) = %+v", tc.input, got)
			}
			if !slices.Equal(CommandWordList(tc.input), tc.words) {
				t.Fatalf("CommandWordList(%q) did not preserve the same raw words", tc.input)
			}
			if len(got.Args) != 0 {
				got.Args[0] = "changed"
				if !slices.Equal(got.Words, tc.words) {
					t.Fatalf("changing Args also changed Words to %q", got.Words)
				}
				grown := append(got.Words, "added raw word")
				if got.Args[0] != "changed" || grown[len(grown)-1] != "added raw word" {
					t.Fatal("appending to Words modified Args")
				}
				if len(got.Words) > 1 {
					got.Words[1] = "raw word changed"
					if got.Args[0] != "changed" {
						t.Fatal("changing Words also changed Args")
					}
				}
			}
		})
	}
}

func TestFindPrepositionLowercasesWithoutAllocation(t *testing.T) {
	words := []string{strings.Repeat("UNMATCHED", 9), "İN", "FRONT", "OF", "box"}
	allocs := testing.AllocsPerRun(20, func() {
		if prep, start, end := findPreposition(words); prep != preposition.InFrontOf || start != 1 || end != 4 {
			t.Fatalf("findPreposition(%q) = %v, %d, %d", words, prep, start, end)
		}
	})
	if allocs != 0 {
		t.Fatalf("mixed-case preposition allocated %.0f times", allocs)
	}
	if prep, _, _ := findPreposition([]string{"uſing"}); prep != preposition.None {
		t.Fatalf("preposition matched a Unicode fold outside the lowercased spelling: %v", prep)
	}
}

func BenchmarkParseCommand(b *testing.B) {
	for _, tc := range []struct{ name, input string }{
		{"say_6words", "say these words describe my red ball"},
		{"put_preposition", `put "red ball" in front of box`},
		{"no_prep_8words", "inspect one two three four five six seven eight"},
		{"uppercase_preposition", `PUT "red ball" IN FRONT OF BOX`},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				ParseCommand(tc.input)
			}
		})
	}
}
