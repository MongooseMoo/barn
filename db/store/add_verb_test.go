package store

import (
	"fmt"
	"math/rand"
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// An index grown one appended verb at a time answers every lookup as the scan
// does, keeps each verb's id position, and stays logarithmically deep.
func TestAppendedVerbIndexMatchesScan(t *testing.T) {
	r := rand.New(rand.NewSource(2418))
	searches := []string{"look", "l", "lo", "get", "ge", "take", "ta", "say", "tell", "abb", "x", "", ":look", ":l", "*", "lo*"}
	for round := range 200 {
		list := randomVerbList(r, 1+r.Intn(70))
		for i, verb := range list {
			verb.id = uint64(1000 + i)
			if round%2 == 1 {
				verb.id = uint64(1000 + i*100 + i%3)
			}
		}
		built := r.Intn(len(list) + 1)
		obj := &Object{verbList: slices.Clone(list[:built])}
		obj.rebuildVerbIndex()
		for n := built; n < len(list); n++ {
			obj.verbList = append(obj.verbList, list[n])
			obj.extendVerbIndex()
			depth := 0
			for idx := obj.verbIdx; idx != nil; idx = idx.prev {
				depth++
			}
			if obj.verbIdx.n != n+1 || depth > 8 {
				t.Fatalf("round %d: index covers %d of %d verbs in %d levels", round, obj.verbIdx.n, n+1, depth)
			}
			for _, search := range searches {
				for _, exec := range []bool{false, true} {
					got, want := obj.verbIdx.lookup(obj.verbList, search, exec), scanVerbList(obj.verbList, search, exec)
					if got != want {
						t.Fatalf("round %d, %d verbs, search %q exec=%v: index=%s scan=%s", round, n+1, search, exec, verbName(got), verbName(want))
					}
				}
			}
			for _, verb := range obj.verbList {
				if obj.verbByID(verb.id) != verb {
					t.Fatalf("round %d: verb id %d not found", round, verb.id)
				}
			}
			if obj.verbByID(1) != nil {
				t.Fatal("unknown id resolved to a verb")
			}
		}
	}
}

// Adding a verb and adopting it shares the nodes already on the object, and
// neither a live rename nor a staged edit afterwards reaches an older image.
func TestAddVerbSharesUnchangedVerbs(t *testing.T) {
	s, ids := immutFixture(t, 1)
	obj := ids[0]
	add := func(name string) {
		t.Helper()
		if _, ec := s.AddVerb(obj, NewVerb([]string{name}, 0, VerbRead|VerbExecute, VerbArgs{}, []string{"return 1;"})); ec != types.E_NONE {
			t.Fatalf("AddVerb(%s): %v", name, ec)
		}
	}
	add("first")
	add("second")
	before := s.load(obj)
	last := len(before.verbList) - 1

	tx := s.BeginSnapshot(0)
	defer tx.Release()
	add("third")
	after := s.load(obj)
	if len(before.verbList) != last+1 || len(after.verbList) != last+2 {
		t.Fatalf("verb counts = %d and %d", len(before.verbList), len(after.verbList))
	}
	tx.MarkLiveMutated()
	if ec := tx.AdoptLiveVerbs(obj); ec != types.E_NONE {
		t.Fatalf("AdoptLiveVerbs: %v", ec)
	}
	view := tx.object(obj)
	for i := range before.verbList {
		if after.verbList[i] != before.verbList[i] || view.verbList[i] != before.verbList[i] {
			t.Fatalf("verb %d was copied", i)
		}
	}

	if ec := tx.SetVerbCodeByIndex(obj, last, []string{"return 2;"}); ec != types.E_NONE {
		t.Fatalf("SetVerbCodeByIndex: %v", ec)
	}
	// Adopting again keeps the staged code without writing it to the live node.
	add("fourth")
	if ec := tx.AdoptLiveVerbs(obj); ec != types.E_NONE {
		t.Fatalf("second AdoptLiveVerbs: %v", ec)
	}
	if got := tx.object(obj).verbList[last].code[0]; got != "return 2;" {
		t.Fatalf("staged code after adoption = %q", got)
	}
	// A delete leaves spare room in its own list; the next add must not write
	// into the older lists.
	if ec := s.DeleteVerb(obj, "fourth"); ec != types.E_NONE {
		t.Fatalf("DeleteVerb: %v", ec)
	}
	add("fifth")
	if got := tx.object(obj).verbList[last+2].names[0]; got != "fourth" {
		t.Fatalf("adopted view's last verb = %q, want fourth", got)
	}
	if ec := s.SetVerbInfo(obj, "second", 0, VerbRead, []string{"renamed"}); ec != types.E_NONE {
		t.Fatalf("SetVerbInfo: %v", ec)
	}
	for _, image := range []*Object{before, after} {
		if verb := image.verbList[last]; verb.names[0] != "second" || verb.code[0] != "return 1;" {
			t.Fatalf("older image changed: %q %q", verb.names, verb.code)
		}
		if image.findVerbByAlias("second", true) == nil || image.findVerbByAlias("renamed", false) != nil || image.findVerbByAlias("fourth", false) != nil {
			t.Fatal("older image's index changed")
		}
	}
}

// One op adds V verbs to one object in one task, each the way the
// add_verb builtin does: publish it, then adopt it into the task's view.
func BenchmarkAddVerb(b *testing.B) {
	for _, size := range []int{300, 3000} {
		b.Run(fmt.Sprintf("V%d", size), func(b *testing.B) {
			verbs := make([]Verb, size)
			for i := range verbs {
				verbs[i] = NewVerb([]string{fmt.Sprint("v", i)}, 0, VerbRead|VerbExecute, VerbArgs{}, nil)
			}
			b.ReportAllocs()
			for b.Loop() {
				s, ids := immutFixture(b, 1)
				tx := s.BeginSnapshot(0)
				for _, verb := range verbs {
					if _, ec := s.AddVerb(ids[0], verb); ec != types.E_NONE {
						b.Fatal(ec)
					}
					tx.MarkLiveMutated()
					if ec := tx.AdoptLiveVerbs(ids[0]); ec != types.E_NONE {
						b.Fatal(ec)
					}
				}
				tx.Release()
			}
		})
	}
}
