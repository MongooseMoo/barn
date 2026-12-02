package format

import (
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/compiler"
	"github.com/MongooseMoo/barn/db/store"
)

func TestLowerUnknownBuiltinsIncludesAnonymousObjects(t *testing.T) {
	id := store.LoadedAnonymousIdentity(7)
	object := store.NewObjectBuilder(id)
	object.AppendVerb(store.NewVerb([]string{"demo"}, 0, store.VerbExecute, store.VerbArgs{}, []string{"return missing_builtin(42);"}))
	database := &Database{AnonymousObjs: []*store.ObjectBuilder{object}}
	compiler := compiler.New(map[string]int{"call_function": 0})
	database.LowerUnknownBuiltinCalls(compiler)
	loaded, err := database.NewStoreFromDatabase()
	if err != nil {
		t.Fatal(err)
	}
	verb, code := loaded.DirectTxn().VerbByIndex(id, 0)
	want := []string{`return call_function("missing_builtin", 42);`}
	if !slices.Equal(verb.Code, want) {
		t.Fatalf("loaded anonymous verb = %q (%v), want %q", verb.Code, code, want)
	}
}
