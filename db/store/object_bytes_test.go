package store

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestObjectBytesTracksReadDependencies(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*Store) types.ErrorCode
		delta  int
	}{
		{"verb added", func(s *Store) types.ErrorCode {
			_, err := s.AddVerb(1, NewVerb([]string{"added", "alias"}, 0, VerbExecute, VerbArgs{}, nil))
			return err
		}, 40 + len("added alias") + 1},
		{"verb deleted", func(s *Store) types.ErrorCode {
			return s.DeleteVerb(1, "verb000")
		}, -(40 + len("verb000 alias000") + 1)},
		{"verb renamed", func(s *Store) types.ErrorCode {
			return s.SetVerbInfoByIndex(1, 0, 0, VerbExecute, []string{"renamed", "longer-alias"})
		}, len("renamed longer-alias") - len("verb000 alias000")},
		{"property value changed", func(s *Store) types.ErrorCode {
			return s.DirectTxn().SetPropertyValue(1, "prop000", types.NewStr("longer"))
		}, len("longer") - len("old")},
		{"verb code installed", func(s *Store) types.ErrorCode {
			return s.DirectTxn().SetVerbCodeByIndex(1, 0, []string{"return 1;"})
		}, len("return 1;")},
		{"property added", func(s *Store) types.ErrorCode {
			return s.DirectTxn().DefineProperty(1, "added", NewProperty(types.NewInt(1), 0, PropRead, false, true))
		}, 16 + len("added") + 1 + 16 + 16},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := objectBytesStore(t, 1)
			direct := s.DirectTxn()
			stale := s.BeginSnapshot(0)
			defer stale.Release()
			before, err := stale.ObjectBytes(1, sourceBytes)
			if err != types.E_NONE {
				t.Fatal(err)
			}
			if err := test.change(s); err != types.E_NONE {
				t.Fatal(err)
			}
			repeated, err := stale.ObjectBytes(1, sourceBytes)
			if err != types.E_NONE || repeated != before {
				t.Fatalf("repeated size = %d, %v; want %d", repeated, err, before)
			}
			// A dependent write to a different object forces read validation.
			if err := stale.SetPropertyValue(2, "guard", types.NewInt(int64(before))); err != types.E_NONE {
				t.Fatal(err)
			}
			fresh, err := direct.ObjectBytes(1, sourceBytes)
			if err != types.E_NONE || fresh-before != test.delta {
				t.Fatalf("size = %d (was %d), error %v, want delta %d", fresh, before, err, test.delta)
			}
			if err := stale.Commit(); err != types.E_INVARG || !stale.ValidationFailed() {
				t.Fatalf("commit after changing size = %v, want validation failure", err)
			}
		})
	}
}

func TestRenewalRebuildsObjectBytesAndCarriesReads(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprintf("sized object changed=%t", changed), func(t *testing.T) {
			s := objectBytesStore(t, 1)
			s.MarkHotProperty(2, "guard")
			tx := s.BeginSnapshot(0)
			defer tx.Release()
			before, ec := tx.ObjectBytes(1, sourceBytes)
			mustOK(t, ec)
			if tx.meta == nil || tx.meta.objectBytes.object == nil {
				t.Fatal("the original size did not populate the memo")
			}
			if changed {
				mustOK(t, s.DirectTxn().SetPropertyValue(1, "prop000", types.NewStr("longer")))
			}
			mustOK(t, s.DirectTxn().SetPropertyValue(2, "guard", types.NewInt(1)))
			_, ec, next := tx.FindPropertyRenewing(2, "guard")
			mustOK(t, ec)
			defer next.Release()
			if changed {
				if next != tx {
					t.Fatal("renewal crossed a change to the observed object size")
				}
				return
			}
			if next == tx {
				t.Fatal("renewal refused an unchanged object size")
			}
			if next.meta != nil && next.meta.objectBytes.object != nil {
				t.Fatal("renewal carried the old object size memo")
			}
			got, ec := next.ObjectBytes(1, sourceBytes)
			if ec != types.E_NONE || got != before || next.meta == nil || next.meta.objectBytes.object == nil {
				t.Fatalf("renewed size = %d (%v), want rebuilt size %d", got, ec, before)
			}
		})
	}
}

func TestObjectBytesRefreshesAfterLocalChanges(t *testing.T) {
	s := objectBytesStore(t, 1)
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	check := func(want int) {
		t.Helper()
		for range 2 {
			got, code := tx.ObjectBytes(1, sourceBytes)
			if code != types.E_NONE || got != want {
				t.Fatalf("size = %d (%v), want %d", got, code, want)
			}
		}
	}
	before, code := tx.ObjectBytes(1, sourceBytes)
	mustOK(t, code)
	write := func(value string) {
		t.Helper()
		_, outcome, code, err := tx.WriteLocalProperty(1, "prop000", types.NewStr(value), func(PropertyView) error { return nil })
		if outcome != LocalWriteDone || code != types.E_NONE || err != nil {
			t.Fatalf("write local property = %v, %v, %v", outcome, code, err)
		}
	}
	write("longer")
	check(before + 3)
	if tx.cachedLocalProperty(1, "prop000") == nil {
		t.Fatal("expected the next write to update the existing slot in place")
	}
	write("short")
	check(before + 2)

	name, code := tx.ObjectName(1)
	mustOK(t, code)
	mustOK(t, tx.SetObjectName(1, name+"!"))
	check(before + 3)

	mustOK(t, s.SetVerbInfoByIndex(1, 0, 0, VerbExecute, []string{"verb000", "alias00"}))
	mustOK(t, tx.AdoptLiveVerbs(1))
	check(before + 2)
}

func TestObjectBytesPreservesValueAccounting(t *testing.T) {
	waif := types.NewWaif(1, 0)
	nested := types.NewMap([][2]types.Value{{types.NewStr("µ"), types.NewList([]types.Value{types.NewInt(1), waif})}})
	for _, test := range []struct {
		name string
		v    types.Value
		want int
	}{
		{"clear", types.None, 16},
		{"integer", types.NewInt(5), 16},
		{"float", types.NewFloat(5.5), 24},
		{"UTF-8 string", types.NewStr("µ"), 19},
		{"object", types.NewObj(1), 16},
		{"anonymous object", types.NewAnon(1), 16},
		{"boolean", types.NewBool(true), 16},
		{"error", types.NewErr(types.E_INVARG), 16},
		{"empty list", types.NewEmptyList(), 32},
		{"empty map", types.NewEmptyMap(), 32},
		{"waif", waif, 72},
		{"nested values", types.NewList([]types.Value{nested, types.NewEmptyList()}), 259},
		{"wide integer keys", types.NewMap([][2]types.Value{
			{types.NewInt(0), types.NewInt(1)},
			{types.NewInt(1 << 32), types.NewInt(2)},
		}), 144},
		{"map key collision in traversal", types.NewMap([][2]types.Value{
			{types.NewFloat(1), types.NewInt(1)},
			{types.NewFloat(math.NaN()), types.NewInt(2)},
		}), 160},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := objectBytesStore(t, 1)
			tx := s.DirectTxn()
			before, code := tx.ObjectBytes(1, sourceBytes)
			mustOK(t, code)
			mustOK(t, tx.SetPropertyValue(1, "prop000", test.v))
			got, code := tx.ObjectBytes(1, sourceBytes)
			mustOK(t, code)
			if want := before - 20 + test.want; got != want {
				t.Fatalf("object size = %d, want %d", got, want)
			}
		})
	}
}

func BenchmarkObjectBytesNestedMap(b *testing.B) {
	s := objectBytesStore(b, 10)
	pairs := make([][2]types.Value, 64)
	for i := range pairs {
		pairs[i] = [2]types.Value{
			types.NewInt(int64(i)),
			types.NewList([]types.Value{types.NewStr("nested"), types.NewFloat(1.5)}),
		}
	}
	tx := s.DirectTxn()
	if code := tx.SetPropertyValue(1, "prop000", types.NewMap(pairs)); code != types.E_NONE {
		b.Fatal(code)
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, code := tx.ObjectBytes(1, sourceBytes); code != types.E_NONE {
			b.Fatal(code)
		}
	}
}

func BenchmarkObjectBytes(b *testing.B) {
	s := objectBytesStore(b, 64)
	tx := s.DirectTxn()
	for b.Loop() {
		if _, err := tx.ObjectBytes(1, sourceBytes); err != types.E_NONE {
			b.Fatal(err)
		}
	}
}

// sourceBytes stands in for the compiler's measure of a program.
func sourceBytes(source []string, _ int) int { return len(strings.Join(source, "\n")) }

func objectBytesStore(t testing.TB, count int) *Store {
	t.Helper()
	store := NewStore()
	for _, id := range []types.ObjID{1, 2} {
		if err := store.Add(NewObject(id, 0)); err != nil {
			t.Fatal(err)
		}
	}
	direct := store.DirectTxn()
	if err := direct.DefineProperty(2, "guard", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); err != types.E_NONE {
		t.Fatal(err)
	}
	for i := range count {
		names := []string{fmt.Sprintf("verb%03d", i), fmt.Sprintf("alias%03d", i)}
		if _, err := store.AddVerb(1, NewVerb(names, 0, VerbExecute, VerbArgs{}, nil)); err != types.E_NONE {
			t.Fatal(err)
		}
		prop := NewProperty(types.NewStr("old"), 0, PropRead|PropWrite, false, true)
		if err := direct.DefineProperty(1, fmt.Sprintf("prop%03d", i), prop); err != types.E_NONE {
			t.Fatal(err)
		}
	}
	return store
}

func TestObjectBytesMeasuresEachCodeInstallationOnce(t *testing.T) {
	s := objectBytesStore(t, 1)
	var measured []int
	size := func() int {
		t.Helper()
		tx := s.BeginSnapshot(0)
		defer tx.Release()
		bytes, code := tx.ObjectBytes(1, func(source []string, loadedVersion int) int {
			measured = append(measured, loadedVersion)
			return sourceBytes(source, loadedVersion)
		})
		mustOK(t, code)
		return bytes
	}
	without := size()
	mustOK(t, s.DirectTxn().SetVerbCodeByIndex(1, 0, []string{"return 1;"}))
	for range 2 {
		if got, want := size(), without+len("return 1;"); got != want {
			t.Fatalf("size = %d, want %d", got, want)
		}
	}
	mustOK(t, s.SetVerbInfoByIndex(1, 0, 0, VerbExecute, []string{"verb000", "alias000"}))
	size()
	if len(measured) != 1 {
		t.Fatalf("measured %d times across a rename, want 1", len(measured))
	}
	mustOK(t, s.DirectTxn().SetVerbCodeByIndex(1, 0, []string{"return 12;"}))
	if got, want := size(), without+len("return 12;"); got != want || len(measured) != 2 {
		t.Fatalf("size after new code = %d (measured %d times), want %d and 2", got, len(measured), want)
	}
}

func TestObjectBytesFollowsWaifChanges(t *testing.T) {
	s := objectBytesStore(t, 1)
	class := s.DirectTxn()
	mustOK(t, class.DefineProperty(2, ":data", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)))
	waif := types.NewWaif(2, 0)
	mustOK(t, class.SetPropertyValue(1, "prop000", waif))
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	before, code := tx.ObjectBytes(1, sourceBytes)
	mustOK(t, code)
	mustOK(t, tx.SetWaifProperty(waif, "data", types.NewStr("abcd")))
	after, code := tx.ObjectBytes(1, sourceBytes)
	mustOK(t, code)
	// A WAIF slot takes no space until it is assigned.
	if want := types.ValueBytes(types.NewStr("abcd")); after-before != want {
		t.Fatalf("size grew by %d, want %d", after-before, want)
	}
}

// A size that counts a WAIF's slots depends on them, so a task that acts on the
// size retries when another task changes the WAIF, and only then.
func TestObjectBytesDependsOnHeldWaif(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprintf("waif changed=%t", changed), func(t *testing.T) {
			s := objectBytesStore(t, 1)
			direct := s.DirectTxn()
			mustOK(t, direct.DefineProperty(2, ":data", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)))
			held, other := types.NewWaif(2, 0), types.NewWaif(2, 0)
			mustOK(t, direct.SetPropertyValue(1, "prop000", held))
			tx := s.BeginSnapshot(0)
			defer tx.Release()
			size, code := tx.ObjectBytes(1, sourceBytes)
			mustOK(t, code)
			mustOK(t, tx.SetPropertyValue(2, "guard", types.NewInt(int64(size))))
			target := other
			if changed {
				target = held
			}
			mustOK(t, direct.SetWaifProperty(target, "data", types.NewStr("abcd")))
			if code := tx.Commit(); tx.ValidationFailed() != changed {
				t.Fatalf("commit = %v, validation failed = %t, want %t", code, tx.ValidationFailed(), changed)
			}
		})
	}
}
