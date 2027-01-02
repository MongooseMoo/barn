package command

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// Resolve finds what a fresh search of the same transaction finds, whatever
// was committed after the live match.
func TestResolveMatchesAFreshSearch(t *testing.T) {
	none := dbstore.VerbArgs{This: "none", Prep: "none", That: "none"}
	verb := func(code string) dbstore.Verb {
		return dbstore.NewVerb([]string{"go"}, 2, dbstore.VerbRead|dbstore.VerbWrite|dbstore.VerbExecute, none, []string{code})
	}
	for name, test := range map[string]struct {
		change func(*dbstore.Store) types.ErrorCode
		code   string // empty when no verb matches any more
	}{
		"nothing":        {func(*dbstore.Store) types.ErrorCode { return types.E_NONE }, "return 4;"},
		"player renamed": {func(s *dbstore.Store) types.ErrorCode { return s.DirectTxn().SetObjectName(2, "other") }, "return 4;"},
		"new code": {func(s *dbstore.Store) types.ErrorCode {
			return s.DirectTxn().SetVerbCode(4, "go", []string{"return 9;"})
		}, "return 9;"},
		"verb added to the player": {func(s *dbstore.Store) types.ErrorCode {
			s.AddVerb(2, verb("return 2;"))
			return types.E_NONE
		}, "return 2;"},
		"player's parent changed": {func(s *dbstore.Store) types.ErrorCode {
			return s.ChangeParents(2, []types.ObjID{5})
		}, "return 5;"},
		"parent's parent removed": {func(s *dbstore.Store) types.ErrorCode {
			return s.ChangeParents(3, nil)
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			store := dbstore.NewStore()
			for id, parents := range map[types.ObjID][]types.ObjID{2: {3}, 3: {4}, 4: nil, 5: nil} {
				builder := dbstore.NewObjectBuilder(id)
				builder.SetOwner(2)
				builder.SetParents(parents)
				if err := store.Add(builder.Build()); err != nil {
					t.Fatal(err)
				}
			}
			store.AddVerb(4, verb("return 4;"))
			store.AddVerb(5, verb("return 5;"))
			cmd := ParseCommand("GO")
			live := FindVerb(store, 2, types.ObjNothing, cmd)
			if live == nil {
				t.Fatal("no live match")
			}
			if ec := test.change(store); ec != types.E_NONE {
				t.Fatal(ec)
			}
			tx := store.BeginSnapshot(0)
			defer tx.Release()
			match, found := live.Resolve(tx)
			if found != (test.code != "") || found && match.Verb.Code[0] != test.code {
				t.Fatalf("found %v %q, want %q", found, match.Verb.Code, test.code)
			}
		})
	}
}
