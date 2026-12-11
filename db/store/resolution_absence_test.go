package store

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestNegativeResolutionConflictsWithRecreate(t *testing.T) {
	for _, subject := range []string{"callable verb", "parent verb", "property", "skipped parent verb", "skipped pass parent", "skipped parent property"} {
		t.Run(subject, func(t *testing.T) {
			s := chparentProbeStore(t)
			if err := s.Recycle(probeVC); err != nil {
				t.Fatal(err)
			}
			// Model a loaded ancestry edge pointing at a recycled slot.
			root := probeVC
			if subject == "skipped parent verb" || subject == "skipped pass parent" || subject == "skipped parent property" {
				root = 6
				b := NewObjectBuilder(root)
				b.SetParents([]types.ObjID{probeVC})
				if err := s.Add(b.Build()); err != nil {
					t.Fatal(err)
				}
			}
			lookup := func(tx *StoreTxn) {
				t.Helper()
				switch subject {
				case "callable verb", "skipped parent verb":
					if _, _, err := tx.FindCallableVerb(root, "probe"); err == nil {
						t.Fatal("found verb before recreate")
					}
				case "parent verb", "skipped pass parent":
					if _, _, err := tx.FindParentVerb(root, "probe"); err == nil {
						t.Fatal("found parent verb before recreate")
					}
				case "property", "skipped parent property":
					if _, ec := tx.FindProperty(root, "probe"); ec != types.E_PROPNF {
						t.Fatalf("missing property: %v", ec)
					}
				}
			}
			warm := s.BeginSnapshot(0)
			lookup(warm)
			warm.Release()
			if _, cached := s.verbMemo().Load(verbResolveKey{objID: root, name: "probe", requireExecute: true}); cached {
				t.Fatal("shared memo cached a lookup that skipped an absent object")
			}
			writer := s.BeginSnapshot(0)
			defer writer.Release()
			stageLogWrite(t, writer)
			lookup(writer)
			lookup(writer)
			if err := s.Recreate(probeVC, probeVA, 0); err != nil {
				t.Fatal(err)
			}
			mustLose(t, writer, ConflictScalar)
		})
	}
}

func TestNumberedCreationPublishesVerbShape(t *testing.T) {
	s := chparentProbeStore(t)
	warmProbeMemo(t, s, probeVC)
	before := s.dispatch.shapeChangeTS.Load()
	writer := s.BeginSnapshot(0)
	defer writer.Release()
	if _, ec := writer.CreateObject([]types.ObjID{probeVA}, 0); ec != types.E_NONE {
		t.Fatal(ec)
	}
	mustCommit(t, writer)
	if got, want := s.dispatch.shapeChangeTS.Load(), s.clock.Load(); got <= before || got != want {
		t.Fatalf("created object published at %d, dispatch shape moved from %d to %d", want, before, got)
	}
	reader := s.BeginSnapshot(0)
	defer reader.Release()
	_, definer, err := reader.FindCallableVerb(probeVC, "probe")
	requireProbeFrom(t, definer, err, probeVA)
	if reader.usedVerbMemo {
		t.Fatal("lookup reused the dispatch memo from before numbered creation")
	}
}
