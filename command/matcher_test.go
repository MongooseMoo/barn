package command

import (
	"fmt"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func TestMatchObjectBareNumberSignChecksObjectZero(t *testing.T) {
	store := dbstore.NewStore()
	if got := MatchObject(store, 2, 3, "#"); got != types.ObjFailedMatch {
		t.Fatalf("bare # with missing object zero = #%d, want failed match", got)
	}
	addCommandTestObject(t, store, 0, "root", types.ObjNothing, nil)
	if got := MatchObject(store, 2, 3, "#"); got != 0 {
		t.Fatalf("bare # = #%d, want #0", got)
	}
	if got := MatchObject(store, 2, 3, "#0x"); got != types.ObjFailedMatch {
		t.Fatalf("#0x = #%d, want failed match", got)
	}
}

func TestMatchObjectCountsDistinctObjects(t *testing.T) {
	store := dbstore.NewStore()
	addCommandTestObject(t, store, 2, "player", types.ObjNothing, []types.ObjID{4})
	addCommandTestObject(t, store, 3, "room", types.ObjNothing, []types.ObjID{4, 5, 6})
	addCommandTestObject(t, store, 4, "lamp shade", 2, nil)
	addCommandTestObject(t, store, 5, "lamp base", 3, nil)
	addCommandTestObject(t, store, 6, "reading light", 3, nil)
	for id, names := range map[types.ObjID][]string{
		4: {"lamp shade", "LAMP SHADE", "lantern", "LANTERN", "lantern case"},
		5: {"reading light"},
		6: {"lamp"},
	} {
		aliases := make([]types.Value, len(names))
		for i, name := range names {
			aliases[i] = types.NewStr(name)
		}
		property := dbstore.NewProperty(types.NewList(aliases), 2, dbstore.PropRead, false, true)
		if code := store.DirectTxn().DefineProperty(id, "aliases", property); code != types.E_NONE {
			t.Fatalf("define aliases on #%d: %v", id, code)
		}
	}

	for _, test := range []struct {
		name string
		want types.ObjID
	}{
		{"lamp", 6}, // Exact alias after two partial matches.
		{"lamp shade", 4},
		{"lamp sh", 4},
		{"lantern", 4},
		{"lan", 4},
		{"lam", types.ObjAmbiguous},
		{"reading light", types.ObjAmbiguous},
		{"candle", types.ObjFailedMatch},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := MatchObject(store, 2, 3, test.name); got != test.want {
				t.Fatalf("MatchObject(%q) = #%d, want #%d", test.name, got, test.want)
			}
		})
	}
}

func BenchmarkParsePlayerCommandSharedPrefix(b *testing.B) {
	for _, size := range []int{128, 1024, 8192} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			store := dbstore.NewStore()
			contents := make([]types.ObjID, size)
			addCommandTestObject(b, store, 2, "player", 3, nil)
			for i := range contents {
				id := types.ObjID(i + 4)
				contents[i] = id
				addCommandTestObject(b, store, id, fmt.Sprintf("lamp %d", i), 3, nil)
			}
			addCommandTestObject(b, store, 3, "room", types.ObjNothing, contents)
			b.ReportAllocs()
			for b.Loop() {
				cmd := ParsePlayerCommand(store, 2, 3, "look lamp")
				if cmd.Dobj != types.ObjAmbiguous {
					b.Fatalf("Dobj = #%d, want AMBIGUOUS", cmd.Dobj)
				}
			}
		})
	}
}

func TestParsePlayerCommandResolvesObjects(t *testing.T) {
	store := dbstore.NewStore()
	addCommandTestObject(t, store, 2, "player", types.ObjNothing, []types.ObjID{4})
	addCommandTestObject(t, store, 3, "room", types.ObjNothing, []types.ObjID{5})
	addCommandTestObject(t, store, 4, "key", 2, nil)
	addCommandTestObject(t, store, 5, "box", 3, nil)

	cmd := ParsePlayerCommand(store, 2, 3, "put key in box")

	if cmd.Dobjstr != "key" {
		t.Fatalf("Dobjstr = %q, want key", cmd.Dobjstr)
	}
	if cmd.Dobj != 4 {
		t.Fatalf("Dobj = #%d, want #4", cmd.Dobj)
	}
	if cmd.Iobjstr != "box" {
		t.Fatalf("Iobjstr = %q, want box", cmd.Iobjstr)
	}
	if cmd.Iobj != 5 {
		t.Fatalf("Iobj = #%d, want #5", cmd.Iobj)
	}
}

func TestFindHuhVerbUsesLocationByDefault(t *testing.T) {
	store := dbstore.NewStore()
	addCommandTestObject(t, store, 2, "player", types.ObjNothing, nil)
	addCommandTestObject(t, store, 3, "room", types.ObjNothing, nil)
	addCommandTestVerb(t, store, 2, "huh")
	addCommandTestVerb(t, store, 3, "huh")

	match := FindHuhVerb(store, 2, 3, false)

	if match == nil {
		t.Fatalf("FindHuhVerb returned nil")
	}
	if match.This != 3 {
		t.Fatalf("huh This = #%d, want location #3", match.This)
	}
	if match.VerbLoc != 3 {
		t.Fatalf("huh VerbLoc = #%d, want #3", match.VerbLoc)
	}
}

func TestFindHuhVerbUsesPlayerWhenEnabled(t *testing.T) {
	store := dbstore.NewStore()
	addCommandTestObject(t, store, 2, "player", types.ObjNothing, nil)
	addCommandTestObject(t, store, 3, "room", types.ObjNothing, nil)
	addCommandTestVerb(t, store, 2, "huh")
	addCommandTestVerb(t, store, 3, "huh")

	match := FindHuhVerb(store, 2, 3, true)

	if match == nil {
		t.Fatalf("FindHuhVerb returned nil")
	}
	if match.This != 2 {
		t.Fatalf("huh This = #%d, want player #2", match.This)
	}
	if match.VerbLoc != 2 {
		t.Fatalf("huh VerbLoc = #%d, want #2", match.VerbLoc)
	}
}

func addCommandTestObject(t testing.TB, store *dbstore.Store, id types.ObjID, name string, location types.ObjID, contents []types.ObjID) {
	t.Helper()
	builder := dbstore.NewObjectBuilder(id)
	builder.SetName(name)
	builder.SetOwner(2)
	builder.SetLocation(location)
	builder.SetContents(contents)
	if err := store.Add(builder.Build()); err != nil {
		t.Fatalf("add object #%d: %v", id, err)
	}
}

func addCommandTestVerb(t *testing.T, store *dbstore.Store, objID types.ObjID, name string) {
	t.Helper()
	_, err := store.AddVerb(objID, dbstore.NewVerb(
		[]string{name},
		2,
		dbstore.VerbRead|dbstore.VerbExecute,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "this"},
		[]string{`return 1;`},
	))
	if err != types.E_NONE {
		t.Fatalf("add verb #%d:%s: %v", objID, name, err)
	}
}

// Toast looks for huh with db_find_callable_verb, which passes over a verb
// without the x flag.
func TestFindHuhVerbNeedsExecutePermission(t *testing.T) {
	store := dbstore.NewStore()
	addCommandTestObject(t, store, 2, "player", types.ObjNothing, nil)
	addCommandTestObject(t, store, 3, "room", types.ObjNothing, nil)
	if _, err := store.AddVerb(3, dbstore.NewVerb([]string{"huh"}, 2, dbstore.VerbDebug,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "this"}, []string{"return 1;"})); err != types.E_NONE {
		t.Fatal(err)
	}
	if match := FindHuhVerb(store, 2, 3, false); match != nil {
		t.Fatalf("FindHuhVerb = %+v, want none", match)
	}
}
