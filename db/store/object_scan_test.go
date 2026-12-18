package store

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// The ASCII path must answer exactly as lowering both strings does.
func TestContainsASCIIFoldMatchesToLower(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	const alphabet = "aAbBzZ@[{ 09"
	random := func(n int) string {
		b := make([]byte, n)
		for i := range b {
			b[i] = alphabet[rng.IntN(len(alphabet))]
		}
		return string(b)
	}
	for range 20000 {
		s, needle := random(rng.IntN(8)), random(rng.IntN(4))
		lowered := strings.ToLower(needle)
		if got, want := containsASCIIFold(s, lowered), strings.Contains(strings.ToLower(s), lowered); got != want {
			t.Fatalf("containsASCIIFold(%q, %q) = %v, want %v", s, lowered, got, want)
		}
	}
}

func TestObjectIDsByNameSubstringFoldsLikeToLower(t *testing.T) {
	s := NewStore()
	// Non-ASCII names and needles, including the Kelvin sign that lowers to
	// ASCII k and a byte that is not UTF-8, keep the lowering path.
	names := []string{"Wizard", "WIZARDRY", "wiz", "\xc3\x89cole", "\xe2\x84\xaaelvin", "kelvin", "Stra\xc3\x9fe", "bad\xffbyte", ""}
	for i, name := range names {
		obj := NewObject(types.ObjID(i), 0)
		obj.setName(name)
		if err := s.Add(obj); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Recycle(1); err != nil {
		t.Fatal(err)
	}
	for _, needle := range []string{"wizard", "WIZ", "\xc3\xa9cole", "k", "\xe2\x84\xaa", "STRASSE", "\xff", "\xef\xbf\xbd", ""} {
		for _, caseSensitive := range []bool{false, true} {
			var want []types.ObjID
			for i, name := range names {
				if i == 1 {
					continue
				}
				found := strings.Contains(name, needle)
				if !caseSensitive {
					found = strings.Contains(strings.ToLower(name), strings.ToLower(needle))
				}
				if found {
					want = append(want, types.ObjID(i))
				}
			}
			if got := s.ObjectIDsByNameSubstring(needle, caseSensitive); !slices.Equal(got, want) {
				t.Errorf("ObjectIDsByNameSubstring(%q, %v) = %v, want %v", needle, caseSensitive, got, want)
			}
		}
	}
}

// Repeating an unchanged lookup records it once, and the one record still
// fails the transaction when an earlier slot frees up.
func TestRepeatedRecycledLookupRecordedOnce(t *testing.T) {
	s := NewStore()
	for _, id := range []types.ObjID{0, 1, 2, 4} {
		if err := s.Add(NewObject(id, 0)); err != nil {
			t.Fatal(err)
		}
	}
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	for range 3 {
		expectNextSlot(t, tx, -1, 3)
	}
	expectNextSlot(t, tx, 4, types.ObjNothing)
	expectNextSlot(t, tx, -1, 3)
	if got := len(tx.meta.recycledReads); got != 3 {
		t.Fatalf("recorded %d lookups, want 3", got)
	}
	stageRecreation(t, tx, 3)
	if err := s.Recycle(2); err != nil {
		t.Fatal(err)
	}
	if ec := tx.Commit(); ec == types.E_NONE || !tx.ValidationFailed() || s.DirectTxn().Valid(3) {
		t.Fatalf("stale allocation published: %v", ec)
	}
}
