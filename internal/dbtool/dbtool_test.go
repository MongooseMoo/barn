package dbtool

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/config"
	dbformat "github.com/MongooseMoo/barn/db/format"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func TestDumpVerbCodePreservesTextContract(t *testing.T) {
	store := inspectionStore(t)
	var out, errOut bytes.Buffer

	if err := DumpVerbCode(&out, &errOut, store, "#1:look"); err != nil {
		t.Fatalf("DumpVerbCode: %v\nstderr: %s", err, errOut.String())
	}

	want := "=== #1:look ===\n" +
		"Names: look l*ook\n" +
		"Owner: #1\n" +
		"Perms: rx\n" +
		"--- Code (1 lines) ---\n" +
		"   1: return \"seen\";\n"
	if got := out.String(); got != want {
		t.Fatalf("DumpVerbCode output:\n%s\nwant:\n%s", got, want)
	}
	if errOut.Len() != 0 {
		t.Fatalf("DumpVerbCode stderr = %q, want empty", errOut.String())
	}
}

// GrepVerbs prints each matching source line as #obj:verb:line: text, nothing
// for no match, and rejects an invalid pattern.
func TestGrepVerbs(t *testing.T) {
	store := inspectionStore(t)
	var out, errOut bytes.Buffer
	if err := GrepVerbs(&out, &errOut, store, `"se+n"`); err != nil {
		t.Fatalf("GrepVerbs: %v\nstderr: %s", err, errOut.String())
	}
	if got, want := out.String(), "#1:look:1: return \"seen\";\n"; got != want {
		t.Fatalf("GrepVerbs output %q, want %q", got, want)
	}
	out.Reset()
	if err := GrepVerbs(&out, &errOut, store, `nowhere`); err != nil || out.Len() != 0 {
		t.Fatalf("no match: err %v output %q", err, out.String())
	}
	if err := GrepVerbs(&out, &errOut, store, `(`); err == nil {
		t.Fatal("invalid pattern accepted")
	}
}

func TestInspectionCommandsUseSharedStore(t *testing.T) {
	store := inspectionStore(t)
	tests := []struct {
		name string
		run  func(*bytes.Buffer, *bytes.Buffer) error
		want []string
	}{
		{name: "list verbs", run: func(out, errOut *bytes.Buffer) error {
			return DumpListVerbs(out, errOut, store, "1")
		}, want: []string{"=== Verbs on #1 (Root) ===", "look l*ook", "lines=1"}},
		{name: "object info", run: func(out, errOut *bytes.Buffer) error {
			return DumpObjInfo(out, errOut, store, "#1")
		}, want: []string{"=== Object #1 ===", "Name:     Root", "Flags:    0x", "wizard", "--- Verbs (1) ---"}},
		{name: "raw object", run: func(out, errOut *bytes.Buffer) error {
			return DumpObjRawCommand(out, errOut, store, "1")
		}, want: []string{"=== Raw Object Data #1 ===", "Name:       \"Root\"", "VerbList:   1 verbs"}},
		{name: "verb lookup", run: func(out, errOut *bytes.Buffer) error {
			return VerbLookupCommand(out, errOut, store, "1:look")
		}, want: []string{"=== Verb Lookup: #1:look ===", "Result: FOUND on #1", "defined directly on this object"}},
		{name: "ancestry", run: func(out, errOut *bytes.Buffer) error {
			return AncestryCommand(out, errOut, store, "#1")
		}, want: []string{"=== Ancestry for #1 (Root) ===", "#1 - Root", "root object - no parent", "Total depth: 0"}},
		{name: "eval", run: func(out, errOut *bytes.Buffer) error {
			return EvalExpression(out, errOut, store, "1 + 2", config.DefaultOptions())
		}, want: []string{"=> 3"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			if err := tt.run(&out, &errOut); err != nil {
				t.Fatalf("inspection: %v\nstdout: %s\nstderr: %s", err, out.String(), errOut.String())
			}
			for _, want := range tt.want {
				if !strings.Contains(out.String(), want) {
					t.Errorf("output missing %q:\n%s", want, out.String())
				}
			}
			if errOut.Len() != 0 {
				t.Errorf("stderr = %q, want empty", errOut.String())
			}
		})
	}
}

func TestVerbLookupReportsMultipleInheritance(t *testing.T) {
	store := inspectionStore(t)
	for _, object := range []struct {
		id      types.ObjID
		name    string
		parents []types.ObjID
	}{
		{2, "First", []types.ObjID{1}},
		{3, "Second", []types.ObjID{1}},
		{4, "Child", []types.ObjID{2, 3, 1}},
	} {
		builder := dbstore.NewObjectBuilder(object.id)
		builder.SetName(object.name)
		builder.SetOwner(1)
		builder.SetLocation(types.ObjNothing)
		builder.SetParents(object.parents)
		if err := store.Add(builder.Build()); err != nil {
			t.Fatalf("add object #%d: %v", object.id, err)
		}
	}
	verb := dbstore.NewVerb([]string{"second"}, 1, dbstore.VerbRead|dbstore.VerbExecute, dbstore.VerbArgs{}, nil)
	if _, err := store.AddVerb(3, verb); err != types.E_NONE {
		t.Fatalf("add verb: %s", err)
	}
	for _, test := range []struct {
		name string
		want string
		miss bool
	}{
		{"second", "Inheritance chain:\n#4 (Child)\n  #3 (Second) *** VERB DEFINED HERE ***\n", false},
		{"look", "Inheritance chain:\n#4 (Child)\n  #2 (First)\n    #1 (Root) *** VERB DEFINED HERE ***\n", false},
		{"missing", "Search path:\n#4 (Child) - 0 verbs\n  #2 (First) - 0 verbs\n    #1 (Root) - 1 verbs\n  #3 (Second) - 1 verbs\n", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			err := VerbLookupCommand(&out, &errOut, store, "#4:"+test.name)
			if (err != nil) != test.miss || errOut.Len() != 0 {
				t.Fatalf("lookup error = %v, stderr = %q", err, errOut.String())
			}
			if !strings.Contains(out.String(), test.want) {
				t.Fatalf("lookup output missing %q:\n%s", test.want, out.String())
			}
			if test.miss && strings.Count(out.String(), "#1 (Root)") != 1 {
				t.Fatalf("miss visited its shared ancestor more than once:\n%s", out.String())
			}
		})
	}
}

func TestInspectionRejectsInvalidSpec(t *testing.T) {
	store := inspectionStore(t)
	var out, errOut bytes.Buffer

	if err := DumpObjInfo(&out, &errOut, store, "not-an-object"); err == nil {
		t.Fatal("DumpObjInfo succeeded, want parse error")
	}
	if got := errOut.String(); !strings.Contains(got, "Error: invalid object ID: not-an-object") {
		t.Fatalf("stderr = %q, want invalid object ID", got)
	}
}

func TestDumpObjInfoPropertyPreview(t *testing.T) {
	store := inspectionStore(t)
	text := types.NewStr(strings.Repeat("a", 55) + "界suffix")
	values := []struct {
		name  string
		value types.Value
		want  string
	}{
		{name: "utf8", value: text, want: `"` + strings.Repeat("a", 55) + "..."},
		{name: "exact", value: types.NewStr(strings.Repeat("a", 58)), want: `"` + strings.Repeat("a", 58) + `"`},
		{name: "nested", value: types.NewList([]types.Value{types.None, types.NewMap([][2]types.Value{
			{types.NewInt(2), types.NewStr(`a"\b`)},
			{types.NewInt(1), types.NewList(nil)},
		})}), want: `{0, [1 -> {}, 2 -> "a\"\\b"]}`},
	}
	for _, tt := range values {
		prop := dbstore.NewProperty(tt.value, 1, dbstore.PropRead, false, true)
		if code := store.DirectTxn().DefineProperty(1, tt.name, prop); code != types.E_NONE {
			t.Fatalf("define %s: %s", tt.name, code)
		}
	}
	var out bytes.Buffer
	if err := DumpObjInfo(&out, io.Discard, store, "#1"); err != nil {
		t.Fatal(err)
	}
	for _, tt := range values {
		want := fmt.Sprintf("  %-25s = %-60s  owner=", tt.name, tt.want)
		if !strings.Contains(out.String(), want) {
			t.Errorf("expected property preview %q in %q", want, out.String())
		}
	}
}

func BenchmarkDumpObjInfoLargePropertyPreview(b *testing.B) {
	store := inspectionStore(b)
	largeString := types.NewStr(strings.Repeat("a", 1<<20))
	value := types.NewMap([][2]types.Value{{types.NewInt(1), types.NewList([]types.Value{largeString})}})
	prop := dbstore.NewProperty(value, 1, dbstore.PropRead, false, true)
	if code := store.DirectTxn().DefineProperty(1, "large", prop); code != types.E_NONE {
		b.Fatal(code)
	}
	for b.Loop() {
		if err := DumpObjInfo(io.Discard, io.Discard, store, "#1"); err != nil {
			b.Fatal(err)
		}
	}
}

func TestDumpDatabaseRejectsUnreadableRoundTrip(t *testing.T) {
	source := filepath.Join(t.TempDir(), "source.db")
	writeDatabaseFixture(t, source)
	target := filepath.Join(t.TempDir(), "target.db")
	loads := 0
	load := func(path string) (*dbformat.Database, error) {
		loads++
		if loads == 2 {
			return nil, errors.New("unreadable output")
		}
		return dbformat.LoadDatabase(path)
	}

	err := dbformat.WriteVerifiedDump(source, target, load)
	if err == nil || !strings.Contains(err.Error(), "reload database: unreadable output") {
		t.Fatalf("dumpDatabase error = %v, want reload failure", err)
	}
	if loads != 2 {
		t.Fatalf("database loads = %d, want source load plus output reload", loads)
	}
}

func TestDumpDatabaseRejectsRoundTripMismatch(t *testing.T) {
	source := filepath.Join(t.TempDir(), "source.db")
	writeDatabaseFixture(t, source)
	target := filepath.Join(t.TempDir(), "target.db")
	previous := []byte("previous database")
	if err := os.WriteFile(target, previous, 0600); err != nil {
		t.Fatal(err)
	}
	loads := 0
	load := func(path string) (*dbformat.Database, error) {
		loads++
		database, err := dbformat.LoadDatabase(path)
		if err != nil {
			return nil, err
		}
		if loads == 2 {
			database.Objects[1].SetName("Changed")
		}
		return database, nil
	}

	err := dbformat.WriteVerifiedDump(source, target, load)
	if err == nil || !strings.Contains(err.Error(), `object #1 name "Root" != "Changed"`) {
		t.Fatalf("WriteVerifiedDump error = %v, want object name mismatch", err)
	}
	if contents, err := os.ReadFile(target); err != nil || !bytes.Equal(contents, previous) {
		t.Fatalf("failed verification changed the target: read error %v, bytes %d", err, len(contents))
	}
}

func TestDumpDatabaseRejectsSourceAlias(t *testing.T) {
	source := filepath.Join(t.TempDir(), "source.db")
	writeDatabaseFixture(t, source)
	original, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(filepath.Dir(source), "alias.db")
	if err := os.Link(source, alias); err != nil {
		t.Fatal(err)
	}
	targets := []string{source, alias, source + ".waifids", source + ".publication", source + ".lock"}
	for _, target := range targets {
		if err := DumpDatabase(source, target); err == nil || !strings.Contains(err.Error(), "aliases source member") {
			t.Errorf("DumpDatabase allowed source alias %s", target)
		}
	}
	if current, err := os.ReadFile(source); err != nil || !bytes.Equal(current, original) {
		t.Fatalf("rejected dump changed the source: read error %v", err)
	}
}

func TestDumpDatabaseRejectsCompanionOutputAlias(t *testing.T) {
	for _, suffix := range []string{".waifids", ".publication", ".lock"} {
		t.Run(suffix, func(t *testing.T) {
			target := filepath.Join(t.TempDir(), "target.db")
			source := target + suffix
			writeDatabaseFixture(t, source)
			original, err := os.ReadFile(source)
			if err != nil {
				t.Fatal(err)
			}
			if err := DumpDatabase(source, target); err == nil || !strings.Contains(err.Error(), "aliases source member") {
				t.Fatalf("DumpDatabase with target companion alias returned %v", err)
			}
			if current, err := os.ReadFile(source); err != nil || !bytes.Equal(current, original) {
				t.Fatalf("rejected dump changed the source: read error %v", err)
			}
		})
	}
}

func TestDumpDatabaseRejectsSymlinkAlias(t *testing.T) {
	source := filepath.Join(t.TempDir(), "source.db")
	writeDatabaseFixture(t, source)
	target := filepath.Join(t.TempDir(), "target.db")
	if err := os.Symlink(source, target+".waifids"); err != nil {
		t.Skipf("cannot create file symlink: %v", err)
	}
	if err := DumpDatabase(source, target); err == nil || !strings.Contains(err.Error(), "aliases source member") {
		t.Fatalf("DumpDatabase with symlink companion alias returned %v", err)
	}
}

func TestDumpDatabaseVerifiesSuccessfulRoundTrip(t *testing.T) {
	source := filepath.Join(t.TempDir(), "source.db")
	writeDatabaseFixture(t, source)
	target := filepath.Join(t.TempDir(), "target.db")

	if err := DumpDatabase(source, target); err != nil {
		t.Fatalf("DumpDatabase: %v", err)
	}
	if _, err := dbformat.LoadDatabase(target); err != nil {
		t.Fatalf("load verified dump: %v", err)
	}
}

func writeDatabaseFixture(t *testing.T, path string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create fixture: %v", err)
	}
	if err := dbformat.NewWriter(f, inspectionStore(t).Snapshot()).WriteDatabase(); err != nil {
		f.Close()
		t.Fatalf("write fixture: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close fixture: %v", err)
	}
}

func inspectionStore(t testing.TB) *dbstore.Store {
	t.Helper()
	store := dbstore.NewStore()
	builder := dbstore.NewObjectBuilder(1)
	builder.SetName("Root")
	builder.SetOwner(1)
	builder.SetLocation(types.ObjNothing)
	builder.SetFlags(dbstore.FlagUser | dbstore.FlagWizard | dbstore.FlagRead)
	if err := store.Add(builder.Build()); err != nil {
		t.Fatalf("add object: %v", err)
	}
	verb := dbstore.NewVerb(
		[]string{"look", "l*ook"},
		1,
		dbstore.VerbRead|dbstore.VerbExecute,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "none"},
		[]string{"return \"seen\";"},
	)
	if _, errCode := store.AddVerb(1, verb); errCode != types.E_NONE {
		t.Fatalf("add verb: %s", errCode)
	}
	return store
}
