package store

import (
	"fmt"
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func setupMoveContentsBatch(t testing.TB, count int) (*Store, []types.ObjID) {
	t.Helper()
	s := NewStore()
	ids := make([]types.ObjID, count)
	add := func(builder *ObjectBuilder) {
		t.Helper()
		if err := s.Add(builder.Build()); err != nil {
			t.Fatal(err)
		}
	}
	for i := range ids {
		id := types.ObjID(i + 1)
		ids[i] = id
		item := NewObjectBuilder(id)
		item.SetLocation(0)
		add(item)
	}
	room := NewObjectBuilder(0)
	room.SetContents(ids)
	add(room)
	return s, ids
}

func TestMoveContentsBatchPublishesAgainstCurrentRoom(t *testing.T) {
	s, ids := setupMoveContentsBatch(t, 5)
	incoming := types.ObjID(6)
	item := NewObjectBuilder(incoming)
	item.SetLocation(types.ObjNothing)
	if err := s.Add(item.Build()); err != nil {
		t.Fatal(err)
	}

	original := s.BeginSnapshot(0)
	defer original.Release()
	moves := s.BeginSnapshot(0)
	defer moves.Release()
	mustOK(t, moves.MoveObject(ids[0], types.ObjNothing, 0))
	mustOK(t, moves.MoveObject(ids[1], types.ObjNothing, 0))
	mustOK(t, moves.MoveObject(ids[0], 0, 2))
	mustOK(t, moves.MoveObject(ids[3], types.ObjNothing, 0))

	mustOK(t, commitMove(t, s, incoming, 0, 2))
	mustOK(t, moves.Commit())
	want := []types.ObjID{incoming, ids[0], ids[2], ids[4]}
	if got := s.load(0).contents; !slices.Equal(got, want) {
		t.Fatalf("committed room contents = %v, want %v", got, want)
	}
	if got := original.object(0).contents; !slices.Equal(got, ids) {
		t.Fatalf("old snapshot contents = %v, want %v", got, ids)
	}
	if got := s.load(ids[1]).location; got != types.ObjNothing {
		t.Fatalf("removed item's location = %v, want #-1", got)
	}

	cancelled := s.BeginSnapshot(0)
	mustOK(t, cancelled.MoveObject(ids[0], types.ObjNothing, 0))
	mustOK(t, cancelled.MoveObject(ids[2], types.ObjNothing, 0))
	cancelled.Release()
	if got := s.load(0).contents; !slices.Equal(got, want) {
		t.Fatalf("room contents after release = %v, want %v", got, want)
	}
}

func TestMoveContentsBatchRemovesDuplicateEntries(t *testing.T) {
	start := []types.ObjID{4, 2, 3, 2, 4, 5}
	deltas := []contentsDelta{
		{id: 2}, {id: 4}, {id: 2},
		{add: true, id: 2, position: 2}, {add: true, id: 2, position: 1},
		{id: 99}, {id: 5},
	}
	want := []types.ObjID{3, 2}
	if got := applyContentsDeltas(start, deltas); !slices.Equal(got, want) {
		t.Fatalf("replayed contents = %v, want %v", got, want)
	}
	if !slices.Equal(start, []types.ObjID{4, 2, 3, 2, 4, 5}) {
		t.Fatalf("original contents changed: %v", start)
	}
}

func TestMoveContentsBatchAppendKeepsIndependentImages(t *testing.T) {
	published := applyContentsDeltas([]types.ObjID{1, 2, 3}, []contentsDelta{{id: 1}})
	first := applyContentsDeltas(published, []contentsDelta{{add: true, id: 4}})
	second := applyContentsDeltas(published, []contentsDelta{{add: true, id: 5}})
	if !slices.Equal(first, []types.ObjID{2, 3, 4}) || !slices.Equal(second, []types.ObjID{2, 3, 5}) {
		t.Fatalf("independent edits from %v produced %v and %v", published, first, second)
	}
}

func BenchmarkMoveContentsBatchCommit(b *testing.B) {
	for _, count := range []int{128, 512, 2048, 4096} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				b.StopTimer()
				s, ids := setupMoveContentsBatch(b, count)
				tx := s.BeginSnapshot(0)
				for _, id := range ids {
					if err := tx.MoveObject(id, types.ObjNothing, 0); err != types.E_NONE {
						b.Fatalf("move #%d: %v", id, err)
					}
				}
				b.StartTimer()
				code := tx.Commit()
				b.StopTimer()
				if code != types.E_NONE || len(s.load(0).contents) != 0 {
					b.Fatalf("commit = %v, room contents = %v", code, s.load(0).contents)
				}
				for _, id := range ids {
					if loc := s.load(id).location; loc != types.ObjNothing {
						b.Fatalf("#%d location = %v, want #-1", id, loc)
					}
				}
				tx.Release()
			}
		})
	}
}
