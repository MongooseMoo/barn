//go:build aspell && cgo

package builtins

import (
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/types"
)

func TestSpellcheckDictionary(t *testing.T) {
	registry, err := NewRegistryFromDescriptors(config.DefaultCapabilities(), Descriptors())
	if err != nil {
		t.Fatal(err)
	}
	check, ok := registry.Get("spellcheck")
	if !ok {
		t.Fatal("Aspell en_US dictionary is unavailable")
	}
	for _, tc := range []struct{ word, suggestion string }{
		{"house", ""}, {"dictionary", ""}, {"planet", ""},
		{"housr", "house"}, {"dictonary", "dictionary"}, {"planett", "planet"},
	} {
		t.Run(tc.word, func(t *testing.T) {
			t.Parallel()
			got := check(nil, []types.Value{types.NewStr(tc.word)})
			if !got.IsNormal() {
				t.Fatal(got)
			}
			if tc.suggestion == "" {
				if got.Val.Type() != types.TYPE_INT || got.Val.Int() != 1 {
					t.Fatalf("accepted word result = %v", got.Val)
				}
				return
			}
			if got.Val.Type() != types.TYPE_LIST {
				t.Fatalf("misspelled word result = %v", got.Val)
			}
			if !slices.ContainsFunc(got.Val.Elements(), func(v types.Value) bool {
				return v.Type() == types.TYPE_STR && v.Str() == tc.suggestion
			}) {
				t.Fatalf("suggestions %v lack %q", got.Val, tc.suggestion)
			}
		})
	}
}
