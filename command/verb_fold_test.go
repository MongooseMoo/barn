package command

import (
	"testing"

	"github.com/MongooseMoo/barn/preposition"
)

func TestCommandAliasFolding(t *testing.T) {
	for _, tc := range []struct {
		pattern, search string
		want            bool
	}{
		{"Ex*amine", "ex", true}, {"Ex*amine", "exam", true},
		{"Ex*amine", "extra", false}, {"EX*", "extra", true},
		{"Éc*outer", "éco", true}, {"EX", "exx", false},
	} {
		if verbNameMatches(tc.pattern, tc.search) != tc.want {
			t.Errorf("%q against %q", tc.pattern, tc.search)
		}
	}
	if _, ok := preposition.ParseAlias("with/using"); ok {
		t.Fatal("canonical spelling is not a single alias")
	}
	if !prepMatches("WITH/USING", preposition.With) || prepMatches("using", preposition.On) {
		t.Fatal("canonical and alias dispatch disagree")
	}
}

func BenchmarkCommandAlias(b *testing.B) {
	for b.Loop() {
		if !verbNameMatches("Ex*amine", "exam") || !prepMatches("with/using", preposition.With) {
			b.Fatal("missed alias")
		}
	}
}
