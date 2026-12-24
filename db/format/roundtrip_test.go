package format

import (
	"bufio"
	"bytes"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func TestLoadRejectsDuplicateAnonymousIdentity(t *testing.T) {
	id := store.LoadedAnonymousIdentity(1)
	database := &Database{AnonymousObjs: []*store.ObjectBuilder{
		store.NewObjectBuilder(id),
		store.NewObjectBuilder(id),
	}}
	loaded, err := database.NewStoreFromDatabase()
	if loaded != nil || err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("load duplicate anonymous identity returned store = %t, error = %v", loaded != nil, err)
	}
}

// Use real construction and writer/reader paths, including shared WAIFs, a WAIF
// cycle, an anonymous self-reference, inherited CLEAR slots and empty programs.
func semanticRoundTripFixture(t *testing.T) *store.Store {
	t.Helper()
	s := store.NewStore()
	w := types.NewWaif(0, 0)
	w.SetProperty("n", types.NewStr("CaseSensitive"))
	w.SetProperty("self", w)
	w.SetProperty("not_declared", types.NewInt(99)) // Not part of the class schema.
	other := types.NewWaif(0, 0)
	other.SetProperty("n", types.NewStr("CaseSensitive"))
	other.SetProperty("self", other)
	root := store.NewObjectBuilder(0)
	root.SetName("Root")
	root.SetOwner(0)
	root.SetFlags(store.FlagUser)
	root.SetLocation(types.ObjNothing)
	root.SetChildren([]types.ObjID{1})
	root.SetContents([]types.ObjID{1})
	names := []string{"Payload", "Alias", ":n", ":self", "Other"}
	root.SetPropOrder(names)
	root.SetPropDefsCount(len(names))
	payload := types.NewList([]types.Value{
		types.NewEmptyMap().MapSet(types.NewStr("Key"), types.NewList([]types.Value{types.NewInt(1), types.NewStr("Last")})),
		types.NewBool(true), types.NewFloat(math.Copysign(0, -1)), types.NewFloat(math.NaN()),
		types.None, types.Unbound, types.NewAnon(store.LoadedAnonymousIdentity(37)), types.NewAnon(store.LoadedAnonymousIdentity(37)), types.NewAnon(store.LoadedAnonymousIdentity(99)), w,
	})
	for i, name := range names {
		value := types.NewInt(int64(i))
		switch i {
		case 0:
			value = payload
		case 1:
			value = w
		case 4:
			value = other
		}
		root.SetProperty(name, store.NewProperty(value, 0, store.PropertyPerms(3), false, true))
	}
	args := store.VerbArgs{This: "this", Prep: "with", That: "any"}
	root.AppendVerb(store.NewVerb([]string{"run", "r*un"}, 0, store.VerbPerms(5), args, []string{"return 1;"}))
	root.AppendVerb(store.NewVerb([]string{"empty"}, 0, 0, args, nil))
	root.SetVerbCodeByIndex(1, []string{})
	root.AppendVerb(store.NewVerb([]string{"unprogrammed"}, 0, 0, args, nil))
	child := store.NewObjectBuilder(1)
	child.SetName("Child")
	child.SetOwner(0)
	child.SetLocation(0)
	child.SetParents([]types.ObjID{0})
	for _, name := range names {
		child.SetProperty(name, store.NewProperty(types.NewInt(999), 0, 3, true, false))
	}
	for _, obj := range []*store.ObjectBuilder{root, child} {
		if err := s.Add(obj.Build()); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []types.ObjID{store.LoadedAnonymousIdentity(37), store.LoadedAnonymousIdentity(99)} {
		anon := store.NewObjectBuilder(id)
		anon.SetAnonymous(true)
		anon.SetName("Anonymous")
		anon.SetOwner(0)
		anon.SetLocation(types.ObjNothing)
		anon.SetPropOrder([]string{"nested"})
		anon.SetPropDefsCount(1)
		anon.SetProperty("nested", store.NewProperty(types.NewAnon(id), 0, 1, false, true))
		s.AddAnonymous(anon.Build())
	}
	s.SetPendingFinalizations([]types.Value{types.NewStr("pending")})
	return s
}

func TestCompareRoundTripStoresWriterReader(t *testing.T) {
	original := semanticRoundTripFixture(t)
	// The fixture's NaN exercises the comparator. Checkpoints refuse NaN
	// (TestCheckpointFormatFiniteFloats), so the written copy holds a finite float.
	txn := original.DirectTxn()
	payload, code := txn.FindProperty(0, "Payload")
	if code != types.E_NONE {
		t.Fatalf("find payload: %v", code)
	}
	if code := txn.SetPropertyValue(0, "Payload", payload.Value.Set(4, types.NewFloat(1.5))); code != types.E_NONE {
		t.Fatalf("set payload: %v", code)
	}
	reloaded, err := dumpAndReload(original)
	if err != nil {
		t.Fatal(err)
	}
	if err := CompareRoundTripStores(original, reloaded); err != nil {
		t.Fatal(err)
	}
	if len(reloaded.Snapshot().AnonymousObjects) != 2 {
		t.Fatal("fixture did not exercise both anonymous objects")
	}
}

func TestRestoredWaifFirstReaders(t *testing.T) {
	original := semanticRoundTripFixture(t)
	if ec := original.DirectTxn().SetPropertyValue(0, "Payload", types.NewInt(0)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	s, err := dumpAndReload(original)
	if err != nil {
		t.Fatal(err)
	}
	alias, ec := s.DirectTxn().FindProperty(0, "Alias")
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	w := alias.Value
	read := func() *store.StoreTxn {
		t.Helper()
		tx := s.BeginSnapshot(0)
		t.Cleanup(tx.Release)
		_, prop, syncErr, ec := tx.FindWaifClassProperty(w, ":n", true)
		if syncErr != types.E_NONE || ec != types.E_NONE || prop.Value.Str() != "CaseSensitive" {
			t.Fatalf("restored override: %v %v %v", prop.Value, syncErr, ec)
		}
		return tx
	}
	a, b := read(), read()
	before := w.LatestWaifImage()
	for _, tx := range []*store.StoreTxn{a, b} {
		if ec := tx.Commit(); ec != types.E_NONE {
			t.Fatalf("two first readers conflicted: %v", ec)
		}
	}
	if w.LatestWaifImage() != before {
		t.Fatal("a read published a new WAIF image")
	}
	stale := read()
	if ec := s.DirectTxn().SetWaifProperty(w, "n", types.NewInt(1)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := stale.CommitPrefix(); ec != types.E_INVARG || !stale.ValidationFailed() {
		t.Fatalf("missed changed field: %v", ec)
	}
}

func TestVerbNamesStringSurvivesCheckpoint(t *testing.T) {
	original := semanticRoundTripFixture(t)
	if errCode := original.DirectTxn().SetPropertyValue(0, "Payload", types.NewInt(0)); errCode != types.E_NONE {
		t.Fatalf("replace NaN fixture before checkpoint: %v", errCode)
	}
	const names = "first   se*cond  "
	if errCode := original.SetVerbInfoByIndexWithNamesString(0, 0, 0, store.VerbExecute, names); errCode != types.E_NONE {
		t.Fatalf("rename verb: %v", errCode)
	}
	const trailingCR = "scan\r"
	if errCode := original.SetVerbInfoByIndexWithNamesString(0, 1, 0, store.VerbRead, trailingCR); errCode != types.E_NONE {
		t.Fatalf("rename second verb: %v", errCode)
	}
	reloaded, err := dumpAndReload(original)
	if err != nil {
		t.Fatal(err)
	}
	got, errCode := reloaded.DirectTxn().VerbByIndex(0, 0)
	if errCode != types.E_NONE || got.NamesString != names || !slices.Equal(got.Names, []string{"first", "se*cond"}) {
		t.Fatalf("reloaded names string %q, aliases %q (%v), want %q and both aliases", got.NamesString, got.Names, errCode, names)
	}
	selected, err := reloaded.DirectTxn().FindVerbOnObject(0, "sec")
	if err != nil || selected.NamesString != names {
		t.Fatalf("reloaded wildcard alias selected %q (%v)", selected.NamesString, err)
	}
	if got, errCode := reloaded.DirectTxn().VerbByIndex(0, 1); errCode != types.E_NONE || got.NamesString != trailingCR {
		t.Fatalf("reloaded second verb = %q (%v), want %q", got.NamesString, errCode, trailingCR)
	}
}

// Toast 2.8 orders bool keys false < true, so a bool-keyed map keeps its key
// order across a dump. WAIF keys are ordered by identity, and a portable reload
// gives every WAIF a fresh identity, so a WAIF-keyed map may come back in a
// different key order (as Toast's, ordered by address, may); the comparator
// still pairs each reloaded entry with the one written for it.
func TestCompareRoundTripStoresIdentityAndBoolKeyedMaps(t *testing.T) {
	original := store.NewStore()
	root := store.NewObjectBuilder(0)
	root.SetName("Root")
	root.SetLocation(types.ObjNothing)
	root.SetPropOrder([]string{"bools", "waifs"})
	root.SetPropDefsCount(2)
	bools := types.NewEmptyMap().MapSet(types.NewBool(true), types.NewStr("true")).MapSet(types.NewBool(false), types.NewStr("false"))
	waifs := types.NewEmptyMap()
	for i := range 12 {
		waifs = waifs.MapSet(types.NewWaif(0, 0), types.NewInt(int64(i)))
	}
	root.SetProperty("bools", store.NewProperty(bools, 0, 1, false, true))
	root.SetProperty("waifs", store.NewProperty(waifs, 0, 1, false, true))
	if err := original.Add(root.Build()); err != nil {
		t.Fatal(err)
	}
	reloaded, err := dumpAndReload(original)
	if err != nil {
		t.Fatal(err)
	}
	after, _ := reloaded.Snapshot().Objects[0].Property("bools")
	if got := after.Value.String(); got != `[false -> "false", true -> "true"]` {
		t.Fatalf("reloaded bool-keyed map = %s, want false before true", got)
	}
	if err := CompareRoundTripStores(original, reloaded); err != nil {
		t.Fatal(err)
	}
	second, err := dumpAndReload(reloaded)
	if err != nil {
		t.Fatal(err)
	}
	if err := CompareRoundTripStores(reloaded, second); err != nil {
		t.Fatal(err)
	}
}

func TestCompareRoundTripStoresInvalidWaifClass(t *testing.T) {
	s := store.NewStore()
	class := store.NewObjectBuilder(0)
	class.SetName("Class")
	class.SetLocation(types.ObjNothing)
	class.SetPropOrder([]string{":ref"})
	class.SetPropDefsCount(1)
	class.SetProperty(":ref", store.NewProperty(types.NewInt(0), 0, 1, false, true))
	waif := types.NewWaif(0, 0)
	waif.SetProperty("ref", types.NewAnon(store.LoadedAnonymousIdentity(37)))
	holder := store.NewObjectBuilder(1)
	holder.SetName("Holder")
	holder.SetLocation(types.ObjNothing)
	holder.SetPropOrder([]string{"payload", "visible"})
	holder.SetPropDefsCount(2)
	holder.SetProperty("payload", store.NewProperty(waif, 0, 1, false, true))
	holder.SetProperty("visible", store.NewProperty(types.NewAnon(store.LoadedAnonymousIdentity(99)), 0, 1, false, true))
	for _, obj := range []*store.ObjectBuilder{class, holder} {
		if err := s.Add(obj.Build()); err != nil {
			t.Fatal(err)
		}
	}
	anon := store.NewObjectBuilder(store.LoadedAnonymousIdentity(37))
	anon.SetAnonymous(true)
	anon.SetName("Anonymous")
	anon.SetLocation(types.ObjNothing)
	anon.SetPropOrder([]string{"self"})
	anon.SetPropDefsCount(1)
	anon.SetProperty("self", store.NewProperty(types.NewAnon(store.LoadedAnonymousIdentity(37)), 0, 1, false, true))
	s.AddAnonymous(anon.Build())
	visible := store.NewObjectBuilder(store.LoadedAnonymousIdentity(99))
	visible.SetAnonymous(true)
	visible.SetName("Visible anonymous")
	visible.SetLocation(types.ObjNothing)
	s.AddAnonymous(visible.Build())
	var seed bytes.Buffer
	if err := NewWriter(&seed, s.Snapshot()).WriteDatabase(); err != nil {
		t.Fatal(err)
	}
	// Produce accepted native bytes with an existing but invalid numbered class.
	// Reader resolution retains that class's override; a snapshot makes its
	// class NOTHING and has none of its overrides.
	header := []byte("#0\nClass\n0\n")
	if bytes.Count(seed.Bytes(), header) != 1 {
		t.Fatal("fixture class header is not unique")
	}
	raw := bytes.Replace(seed.Bytes(), header, []byte("#0\nClass\n"+strconv.Itoa(int(store.FlagInvalid))+"\n"), 1)
	database, err := parseDatabaseWithWaifIdentities(bufio.NewReader(bytes.NewReader(raw)), nil)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := database.NewStoreFromDatabase()
	if err != nil {
		t.Fatal(err)
	}
	// The class is gone, so the snapshot has neither the override nor the
	// anonymous object only the override reached.
	seeded, before := s.Snapshot(), loaded.Snapshot()
	if len(seeded.AnonymousObjects) != 2 || len(before.AnonymousObjects) != 1 {
		t.Fatalf("anonymous objects with a valid, invalid class: %d, %d; want 2, 1",
			len(seeded.AnonymousObjects), len(before.AnonymousObjects))
	}
	seededVisible, _ := seeded.Objects[1].Property("visible")
	beforeVisible, _ := before.Objects[1].Property("visible")
	if seededVisible.Value.Obj() == beforeVisible.Value.Obj() {
		t.Fatal("fixture did not exercise the surviving identity's serialization-ID shift")
	}
	reloaded, err := dumpAndReload(loaded)
	if err != nil {
		t.Fatal(err)
	}
	if after := reloaded.Snapshot(); len(after.AnonymousObjects) != 1 {
		t.Fatalf("reloaded anonymous objects = %d, want 1", len(after.AnonymousObjects))
	}
	if err := CompareRoundTripStores(loaded, reloaded); err != nil {
		t.Fatal(err)
	}
	second, err := dumpAndReload(reloaded)
	if err != nil {
		t.Fatal(err)
	}
	if err := CompareRoundTripStores(reloaded, second); err != nil {
		t.Fatal(err)
	}
}

func TestCompareRoundTripStoresTrackedDatabases(t *testing.T) {
	for _, path := range []string{"../../Test_fresh2.db", "testdata/Anon6.db", "testdata/toastcore.db"} {
		t.Run(path, func(t *testing.T) {
			database, err := LoadDatabase(path)
			if err != nil {
				t.Fatal(err)
			}
			s, err := database.NewStoreFromDatabase()
			if err != nil {
				t.Fatal(err)
			}
			// As in FuzzReadDatabase, the first dump normalizes loaded slot
			// layouts. Check the semantic idempotence of the next dump.
			first, err := dumpAndReload(s)
			if err != nil {
				t.Fatal(err)
			}
			second, err := dumpAndReload(first)
			if err != nil {
				t.Fatal(err)
			}
			if err := CompareRoundTripStores(first, second); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCompareRoundTripStoresDetectsMutation(t *testing.T) {
	mutateProperty := func(o *store.SnapshotObject, name string, change func(*store.PropertyView)) {
		p, _ := o.Property(name)
		change(&p)
		o.SetProperty(name, store.NewProperty(p.Value, p.Owner, p.Perms, p.Clear, p.Defined))
	}
	property := func(s *store.Snapshot, change func(*store.PropertyView)) {
		mutateProperty(s.Objects[0], "payload", change)
	}
	verb := func(s *store.Snapshot) *store.VerbView { return &s.Objects[0].VerbList[0] }
	waif := func(s *store.Snapshot, class, owner types.ObjID, value string) {
		w := types.NewWaif(class, owner)
		w.SetProperty("n", types.NewStr(value))
		w.SetProperty("self", w)
		mutateProperty(s.Objects[0], "alias", func(p *store.PropertyView) { p.Value = w })
		property(s, func(p *store.PropertyView) { p.Value = p.Value.Set(10, w) })
	}
	cases := []struct {
		name, witness string
		mutate        func(*store.Snapshot)
	}{
		{"max object", "max object", func(s *store.Snapshot) { s.MaxObject++ }},
		{"same player count", "player identities", func(s *store.Snapshot) { s.Players[0] = 1 }},
		{"object missing", "existence", func(s *store.Snapshot) { delete(s.Objects, 1) }},
		{"name case", "name ", func(s *store.Snapshot) { s.Objects[0].Name = "root" }},
		{"flags", "flags ", func(s *store.Snapshot) { s.Objects[0].Flags ^= store.FlagRead }},
		{"owner", "owner #", func(s *store.Snapshot) { s.Objects[0].Owner = 1 }},
		{"location", "relationships", func(s *store.Snapshot) { s.Objects[1].Location = -1 }},
		{"parents", "relationships", func(s *store.Snapshot) { s.Objects[1].Parents = nil }},
		{"children", "relationships", func(s *store.Snapshot) { s.Objects[0].Children = nil }},
		{"contents", "relationships", func(s *store.Snapshot) { s.Objects[0].Contents = nil }},
		{"last move", "last_move", func(s *store.Snapshot) { s.Objects[0].LastMove = types.NewInt(1) }},
		{"definitions", "property definitions/order", func(s *store.Snapshot) { s.Objects[0].PropDefsCount-- }},
		{"property display case", "property definitions/order", func(s *store.Snapshot) { s.PropertyNames[0][0] = "payload" }},
		{"property order", "property definitions/order", func(s *store.Snapshot) {
			s.PropertyNames[0][0], s.PropertyNames[0][1] = s.PropertyNames[0][1], s.PropertyNames[0][0]
		}},
		{"property value", "value/metadata", func(s *store.Snapshot) { property(s, func(p *store.PropertyView) { p.Value = types.NewInt(0) }) }},
		{"property owner", "value/metadata", func(s *store.Snapshot) { property(s, func(p *store.PropertyView) { p.Owner = 1 }) }},
		{"property perms", "value/metadata", func(s *store.Snapshot) { property(s, func(p *store.PropertyView) { p.Perms ^= 1 }) }},
		{"property clear", "value/metadata", func(s *store.Snapshot) { property(s, func(p *store.PropertyView) { p.Clear = true }) }},
		{"boolean type", "value/metadata", func(s *store.Snapshot) {
			property(s, func(p *store.PropertyView) { p.Value = p.Value.Set(2, types.NewInt(1)) })
		}},
		{"signed zero", "value/metadata", func(s *store.Snapshot) {
			property(s, func(p *store.PropertyView) { p.Value = p.Value.Set(3, types.NewFloat(0)) })
		}},
		{"NaN replaced", "value/metadata", func(s *store.Snapshot) {
			property(s, func(p *store.PropertyView) { p.Value = p.Value.Set(4, types.NewFloat(0)) })
		}},
		{"unbound versus clear", "value/metadata", func(s *store.Snapshot) {
			property(s, func(p *store.PropertyView) { p.Value = p.Value.Set(6, types.None) })
		}},
		{"last list element", "value/metadata", func(s *store.Snapshot) {
			property(s, func(p *store.PropertyView) { p.Value = p.Value.Set(p.Value.Len(), types.NewInt(0)) })
		}},
		{"nested map value case", "value/metadata", func(s *store.Snapshot) {
			property(s, func(p *store.PropertyView) {
				p.Value = p.Value.Set(1, types.NewEmptyMap().MapSet(types.NewStr("Key"), types.NewList([]types.Value{types.NewInt(1), types.NewStr("last")})))
			})
		}},
		{"verb alias", "verb 0", func(s *store.Snapshot) { verb(s).Names = []string{"different"} }},
		{"verb owner", "verb 0", func(s *store.Snapshot) { verb(s).Owner = 1 }},
		{"verb perms", "verb 0", func(s *store.Snapshot) { verb(s).Perms ^= 1 }},
		{"verb args", "verb 0", func(s *store.Snapshot) { verb(s).ArgSpec.This = "any" }},
		{"verb prep", "verb 0", func(s *store.Snapshot) { verb(s).ArgSpec.Prep = "at/to" }},
		{"verb source", "verb 0", func(s *store.Snapshot) { verb(s).Code = []string{"return 2;"} }},
		{"empty program presence", "verb 1", func(s *store.Snapshot) { s.Objects[0].VerbList[1].HasProgram = false }},
		{"anonymous missing", "value/metadata", func(s *store.Snapshot) { s.AnonymousObjects = s.AnonymousObjects[:1] }},
		{"anonymous identity", "value/metadata", func(s *store.Snapshot) { s.AnonymousObjects[0].ID++ }},
		{"anonymous value", "value/metadata", func(s *store.Snapshot) {
			mutateProperty(s.AnonymousObjects[0], "nested", func(p *store.PropertyView) { p.Value = types.NewInt(0) })
		}},
		{"anonymous alias", "value/metadata", func(s *store.Snapshot) {
			property(s, func(p *store.PropertyView) { p.Value = p.Value.Set(8, types.NewAnon(s.AnonymousObjects[1].ID)) })
		}},
		{"anonymous alias merge", "value/metadata", func(s *store.Snapshot) {
			property(s, func(p *store.PropertyView) { p.Value = p.Value.Set(9, types.NewAnon(s.AnonymousObjects[0].ID)) })
		}},
		{"waif alias split", "value/metadata", func(s *store.Snapshot) {
			w := types.NewWaif(0, 0)
			w.SetProperty("n", types.NewStr("CaseSensitive"))
			w.SetProperty("self", w)
			mutateProperty(s.Objects[0], "alias", func(p *store.PropertyView) { p.Value = w })
		}},
		{"waif alias merge", "value/metadata", func(s *store.Snapshot) {
			alias, _ := s.Objects[0].Property("alias")
			mutateProperty(s.Objects[0], "other", func(p *store.PropertyView) { p.Value = alias.Value })
		}},
		{"waif class", "value/metadata", func(s *store.Snapshot) { waif(s, 1, 0, "CaseSensitive") }},
		{"waif owner", "value/metadata", func(s *store.Snapshot) { waif(s, 0, 1, "CaseSensitive") }},
		{"waif override case", "value/metadata", func(s *store.Snapshot) { waif(s, 0, 0, "casesensitive") }},
		{"pending finalization", "pending finalizations", func(s *store.Snapshot) { s.PendingFinalizations = nil }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, b := semanticRoundTripFixture(t).Snapshot(), semanticRoundTripFixture(t).Snapshot()
			if err := compareRoundTripSnapshots(a, b); err != nil {
				t.Fatalf("unmodified fixture: %v", err)
			}
			tc.mutate(&b)
			if err := compareRoundTripSnapshots(a, b); err == nil || !strings.Contains(err.Error(), tc.witness) {
				t.Fatalf("mutation %q: got %v, want witness %q", tc.name, err, tc.witness)
			}
		})
	}
}
