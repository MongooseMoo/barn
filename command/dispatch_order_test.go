package command

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	dbformat "github.com/MongooseMoo/barn/db/format"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/preposition"
	"github.com/MongooseMoo/barn/types"
)

func TestFindVerbMatchesStoredCanonicalPrepositions(t *testing.T) {
	const (
		player types.ObjID = iota
		room
		ball
		box
		table
	)
	store := dbstore.NewStore()
	addCommandTestObject(t, store, player, "player", room, nil)
	addCommandTestObject(t, store, room, "room", types.ObjNothing, []types.ObjID{player, ball, box, table})
	addCommandTestObject(t, store, ball, "ball", room, nil)
	addCommandTestObject(t, store, box, "box", room, nil)
	addCommandTestObject(t, store, table, "table", room, nil)
	addDispatchTestVerb(t, store, player, "put", dbstore.VerbArgs{This: "any", Prep: "in", That: "any"}, "return 1;")
	addDispatchTestVerb(t, store, player, "put", dbstore.VerbArgs{This: "any", Prep: "on", That: "any"}, "return 2;")
	addDispatchTestVerb(t, store, player, "put", dbstore.VerbArgs{This: "any", Prep: "none", That: "none"}, "return 3;")

	var buffer bytes.Buffer
	if err := dbformat.NewWriter(&buffer, store.Snapshot()).WriteDatabase(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "prepositions.db")
	if err := os.WriteFile(path, buffer.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	database, err := dbformat.LoadDatabaseReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := database.NewStoreFromDatabase()
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ input, stored string }{
		{"put ball in box", "in/inside/into"},
		{"put ball inside box", "in/inside/into"},
		{"put ball on table", "on top of/on/onto/upon"},
		{"put ball on top of table", "on top of/on/onto/upon"},
		{"put ball", "none"},
		{"put ball with box", ""},
	} {
		t.Run(tc.input, func(t *testing.T) {
			cmd := ParsePlayerCommand(loaded, player, room, tc.input)
			if cmd.Dobj != ball {
				t.Fatalf("resolved direct object = %d; want ball %d", cmd.Dobj, ball)
			}
			match := FindVerb(loaded, player, room, cmd)
			if tc.stored == "" {
				if match != nil {
					t.Errorf("matched %q; want no verb for this preposition", match.Verb.ArgSpec.Prep)
				}
				return
			}
			if match == nil {
				t.Fatalf("no match; want stored preposition %q", tc.stored)
			}
			if got := match.Verb.ArgSpec.Prep; got != tc.stored {
				t.Errorf("matched %q; want stored preposition %q", got, tc.stored)
			}
		})
	}
}

func TestStoredPrepositionMatchingRetainsLegacyCases(t *testing.T) {
	for _, want := range preposition.All() {
		canonical, _ := want.Canonical()
		if !prepMatches(canonical, want) || prepMatches(canonical, preposition.None) {
			t.Errorf("canonical %q must match %v and reject the no-preposition case", canonical, want)
		}
	}
	for _, tc := range []struct {
		stored string
		cmd    preposition.Spec
		want   bool
	}{
		{"", preposition.On, true},
		{"unknown legacy value", preposition.In, true},
		{"ANY", preposition.None, true},
		{"any", preposition.From, true},
		{"none", preposition.None, true},
		{"none", preposition.In, false},
		{"InTo", preposition.In, true},
		{"InTo", preposition.On, false},
	} {
		if got := prepMatches(tc.stored, tc.cmd); got != tc.want {
			t.Errorf("prepMatches(%q, %v) = %v; want %v", tc.stored, tc.cmd, got, tc.want)
		}
	}
}

func addDispatchTestVerb(t *testing.T, store *dbstore.Store, objID types.ObjID, names string, args dbstore.VerbArgs, code string) {
	t.Helper()
	_, err := store.AddVerb(objID, dbstore.NewVerb([]string{names}, 2,
		dbstore.VerbRead|dbstore.VerbExecute, args, []string{code}))
	if err != types.E_NONE {
		t.Fatalf("add verb #%d:%s: %v", objID, names, err)
	}
}

func TestFindVerbSearchesFirstParentAncestry(t *testing.T) {
	const (
		player types.ObjID = iota + 1
		deep
		left
		right
		leaf
	)
	store := dbstore.NewStore()
	for id := player; id <= leaf; id++ {
		addCommandTestObject(t, store, id, "", types.ObjNothing, nil)
	}
	if ec := store.ChangeParents(left, []types.ObjID{deep}); ec != types.E_NONE {
		t.Fatalf("set left parent: %v", ec)
	}
	object := dbstore.VerbArgs{This: "this", Prep: "none", That: "none"}
	noObject := dbstore.VerbArgs{This: "none", Prep: "none", That: "none"}
	addDispatchTestVerb(t, store, deep, "probe", object, "return 1;")
	addDispatchTestVerb(t, store, right, "probe", object, "return 2;")
	addDispatchTestVerb(t, store, deep, "fallback", noObject, "return 1;")
	addDispatchTestVerb(t, store, right, "fallback", object, "return 2;")

	for _, test := range []struct {
		name    string
		parents []types.ObjID
		verb    string
		want    types.ObjID
	}{
		{"first parent's ancestor", []types.ObjID{left, right}, "probe", deep},
		{"reversed parents", []types.ObjID{right, left}, "probe", right},
		{"argument mismatch", []types.ObjID{left, right}, "fallback", right},
	} {
		t.Run(test.name, func(t *testing.T) {
			if ec := store.ChangeParents(leaf, test.parents); ec != types.E_NONE {
				t.Fatalf("set leaf parents: %v", ec)
			}
			cmd := NewParsedCommand()
			cmd.Verb = test.verb
			cmd.Dobj = leaf
			match := FindVerb(store, player, types.ObjNothing, cmd)
			if match == nil {
				t.Fatal("command found no matching verb")
			}
			if match.VerbLoc != test.want || match.This != leaf {
				t.Fatalf("command chose definer #%d with this #%d, want definer #%d with this #%d", match.VerbLoc, match.This, test.want, leaf)
			}
		})
	}
}

// Two verbs on one object may share their first name and differ in argument
// specs. The command must reach the one whose specs match.
func TestFindVerbReachesASecondVerbWithTheSameName(t *testing.T) {
	store := dbstore.NewStore()
	addCommandTestObject(t, store, 2, "player", types.ObjNothing, nil)
	addDispatchTestVerb(t, store, 2, "put", dbstore.VerbArgs{This: "this", Prep: "none", That: "none"}, "return 1;")
	addDispatchTestVerb(t, store, 2, "put", dbstore.VerbArgs{This: "none", Prep: "none", That: "none"}, "return 2;")

	cmd := NewParsedCommand()
	cmd.Verb = "put"
	match := FindVerb(store, 2, types.ObjNothing, cmd)
	if match == nil {
		t.Fatal("`put` with no object found no verb; the second `put` takes no object")
	}
	if got := match.Verb.Code[0]; got != "return 2;" {
		t.Fatalf("matched the verb with code %q, want the second `put`", got)
	}
}

// When two verbs on one object both match, the one defined first wins.
func TestFindVerbPrefersTheVerbDefinedFirst(t *testing.T) {
	store := dbstore.NewStore()
	addCommandTestObject(t, store, 2, "player", types.ObjNothing, nil)
	none := dbstore.VerbArgs{This: "none", Prep: "none", That: "none"}
	addDispatchTestVerb(t, store, 2, "a*bc", none, "return 1;")
	for _, name := range []string{"ab", "abc", "ab*c", "a*b", "*"} {
		addDispatchTestVerb(t, store, 2, name, none, "return 2;")
	}

	cmd := NewParsedCommand()
	cmd.Verb = "ab"
	for attempt := 0; attempt < 200; attempt++ {
		match := FindVerb(store, 2, types.ObjNothing, cmd)
		if match == nil {
			t.Fatal("`ab` found no verb")
		}
		if got := match.Verb.Names[0]; got != "a*bc" {
			t.Fatalf("attempt %d matched %q, want the first verb a*bc", attempt, got)
		}
	}
}

// An ancestor's verb is found, and the child's verb comes before it.
func TestFindVerbSearchesTheChildBeforeItsParent(t *testing.T) {
	store := dbstore.NewStore()
	addCommandTestObject(t, store, 1, "parent", types.ObjNothing, nil)
	builder := dbstore.NewObjectBuilder(2)
	builder.SetName("player")
	builder.SetOwner(2)
	builder.SetParents([]types.ObjID{1})
	if err := store.Add(builder.Build()); err != nil {
		t.Fatalf("add object #2: %v", err)
	}
	none := dbstore.VerbArgs{This: "none", Prep: "none", That: "none"}
	addDispatchTestVerb(t, store, 1, "wave", none, "return 1;")
	addDispatchTestVerb(t, store, 1, "bow", none, "return 1;")
	addDispatchTestVerb(t, store, 2, "wave", none, "return 2;")

	cmd := NewParsedCommand()
	cmd.Verb = "wave"
	match := FindVerb(store, 2, types.ObjNothing, cmd)
	if match == nil || match.VerbLoc != 2 || match.This != 2 {
		t.Fatalf("`wave` matched %+v, want the verb defined on #2", match)
	}
	cmd.Verb = "bow"
	match = FindVerb(store, 2, types.ObjNothing, cmd)
	if match == nil || match.VerbLoc != 1 || match.This != 2 {
		t.Fatalf("`bow` matched %+v, want the verb defined on #1 with this #2", match)
	}
}
