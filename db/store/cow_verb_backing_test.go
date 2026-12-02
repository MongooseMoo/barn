package store

import (
	"fmt"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestPublishedVerbBacking(t *testing.T) {
	for _, method := range []string{"builder", "add verb"} {
		t.Run(method, func(t *testing.T) {
			s := NewStore()
			builder := NewObjectBuilder(1)
			builder.SetProperty("value", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true))
			names := []string{"read"}
			code := []string{"return 1;"}
			verb := NewVerb(names, 0, VerbExecute, VerbArgs{}, code)
			if method == "builder" {
				builder.AppendVerb(verb)
			}
			if err := s.Add(builder.Build()); err != nil {
				t.Fatal(err)
			}
			if method == "add verb" {
				if _, code := s.AddVerb(1, verb); code != types.E_NONE {
					t.Fatalf("add verb: %v", code)
				}
			}
			names[0] = "changed"
			code[0] = "return 2;"
			reader := s.BeginSnapshot(0)
			defer reader.Release()
			before := s.load(1)
			if view, code := reader.VerbByIndex(1, 0); code != types.E_NONE || view.Names[0] != "read" || view.Code[0] != "return 1;" {
				t.Errorf("published verb aliases caller input: %+v (%v)", view, code)
			}
			if code := commitVerbBackingProperty(s, 1); code != types.E_NONE {
				t.Fatalf("property commit: %v", code)
			}
			after := s.load(1)
			if after == before || &after.verbList[0] != &before.verbList[0] {
				t.Error("property commit did not publish a new image sharing the unchanged verb slice")
			}
			if code := s.SetVerbInfoByIndex(1, 0, 0, VerbExecute, []string{"renamed"}); code != types.E_NONE {
				t.Fatalf("rename verb: %v", code)
			}
			if view, code := reader.VerbByIndex(1, 0); code != types.E_NONE || view.Names[0] != "read" || view.Code[0] != "return 1;" {
				t.Errorf("mutation changed the snapshot's verb: %+v (%v)", view, code)
			}
			if view, code := s.DirectTxn().VerbByIndex(1, 0); code != types.E_NONE || view.Names[0] != "renamed" {
				t.Errorf("current verb did not reflect the rename: %+v (%v)", view, code)
			}
		})
	}
}

func BenchmarkPropertyCommitVerbBacking(b *testing.B) {
	for _, verbs := range []int{0, 64} {
		b.Run(fmt.Sprintf("verbs=%d", verbs), func(b *testing.B) {
			s := NewStore()
			builder := NewObjectBuilder(1)
			builder.SetProperty("value", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true))
			for i := range verbs {
				builder.AppendVerb(NewVerb([]string{fmt.Sprintf("verb%d", i)}, 0, VerbExecute, VerbArgs{}, []string{"return 1;"}))
			}
			if err := s.Add(builder.Build()); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				if code := commitVerbBackingProperty(s, int64(i)); code != types.E_NONE {
					b.Fatalf("property commit: %v", code)
				}
			}
		})
	}
}

func commitVerbBackingProperty(s *Store, value int64) types.ErrorCode {
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	if code := tx.SetPropertyValue(1, "value", types.NewInt(value)); code != types.E_NONE {
		return code
	}
	return tx.Commit()
}
