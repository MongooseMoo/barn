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

func TestOrderedEdgesCurrentRoom(t *testing.T) {
	s, ids := setupMoveContentsBatch(t, 4096)
	old := s.BeginSnapshot(0)
	defer old.Release()
	initial := old.object(0).contents
	saved, ec := old.ContentsValue(0)
	mustOK(t, ec)
	first, second := s.BeginSnapshot(0), s.BeginSnapshot(0)
	defer first.Release()
	defer second.Release()
	mustOK(t, first.MoveObject(1, 0, 3))
	mustOK(t, second.MoveObject(4096, 0, 1))
	if got, ec := first.Contents(0); ec != types.E_NONE || !slices.Equal(got[:4], []types.ObjID{2, 3, 1, 4}) {
		t.Fatalf("private contents: %v %v", got, ec)
	}
	mustOK(t, first.Commit())
	mustOK(t, second.Commit())
	got := s.load(0).contents
	if initial.wide == nil || got.wide == nil || initial.wide.blocks[10] != got.wide.blocks[10] {
		t.Fatal("untouched block not shared")
	}
	if !slices.Equal(initial.ids(), ids) || !slices.Equal(got.ids()[:5], []types.ObjID{4096, 2, 3, 1, 4}) {
		t.Fatal("old snapshot changed or move did not rebase")
	}
	current, ec := s.DirectTxn().ContentsValue(0)
	mustOK(t, ec)
	if !current.Equal(types.NewObjectList(got.ids())) || !saved.Equal(types.NewObjectList(ids)) {
		t.Fatal("contents lists do not match their respective snapshots after rebase")
	}
}

func TestOrderedEdgesFlatRebase(t *testing.T) {
	for _, size := range []int{1, 8, 32, 128} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			s, ids := setupMoveContentsBatch(t, size)
			old := s.BeginSnapshot(0)
			defer old.Release()
			first, second := s.BeginSnapshot(0), s.BeginSnapshot(0)
			defer first.Release()
			defer second.Release()
			mustOK(t, first.MoveObject(ids[0], 0, 0))
			if size > 1 {
				mustOK(t, second.MoveObject(ids[size-1], 0, 1))
			}
			private := first.object(0).contents.flat
			mustOK(t, first.Commit())
			live := s.load(0).contents.flat
			if size >= 8 && &private[0] != &live[0] {
				t.Fatal("unchanged room replayed a move")
			}
			if size > 1 {
				mustOK(t, second.Commit())
				want := append([]types.ObjID{ids[size-1]}, ids[1:size-1]...)
				want = append(want, ids[0])
				if got := s.load(0).contents.flat; !slices.Equal(got, want) {
					t.Fatalf("same-length rebase lost an edit: %v, want %v", got, want)
				}
				batch := s.BeginSnapshot(0)
				defer batch.Release()
				mustOK(t, batch.MoveObject(ids[1], 0, 1))
				mustOK(t, batch.MoveObject(ids[0], 0, 1))
				mustOK(t, batch.Commit())
				if got := s.load(0).contents.flat; !slices.Equal(got[:2], ids[:2]) {
					t.Fatalf("second move not applied: %v", got)
				}
			}
			if !slices.Equal(old.object(0).contents.flat, ids) {
				t.Fatal("snapshot mutated by a subsequent move")
			}
		})
	}
}

func TestOrderedEdgesMatchFlat(t *testing.T) {
	want := make([]types.ObjID, 4096)
	for i := range want {
		want[i] = types.ObjID(i % 4000)
	}
	got := edgesFrom(slices.Clone(want))
	for i := 0; i < 4800; i++ {
		delta := contentsDelta{id: types.ObjID(i)}
		if i >= 3700 {
			delta.add = true
			delta.position = int64(i%11 + 1)
		}
		want = applyContentsDeltas(want, []contentsDelta{delta})
		got = got.apply([]contentsDelta{delta})
		if got.len() != len(want) || !slices.Equal(got.ids(), want) {
			t.Fatalf("membership or order diverged at edit %d", i)
		}
	}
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
	if got := s.load(0).contents.ids(); !slices.Equal(got, want) {
		t.Fatalf("committed room contents = %v, want %v", got, want)
	}
	if got := original.object(0).contents.ids(); !slices.Equal(got, ids) {
		t.Fatalf("old snapshot contents = %v, want %v", got, ids)
	}
	if got := s.load(ids[1]).location; got != types.ObjNothing {
		t.Fatalf("removed item's location = %v, want #-1", got)
	}

	cancelled := s.BeginSnapshot(0)
	mustOK(t, cancelled.MoveObject(ids[0], types.ObjNothing, 0))
	mustOK(t, cancelled.MoveObject(ids[2], types.ObjNothing, 0))
	cancelled.Release()
	if got := s.load(0).contents.ids(); !slices.Equal(got, want) {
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
				if code != types.E_NONE || s.load(0).contents.len() != 0 {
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

// A resident moves to the end of a wide room. Both the transaction and
// publication have to edit the same ordered inverse edge. 512, 1023 and 2047
// straddle wideEdgeThreshold: measure them before moving it.
func BenchmarkWideRoomMove(b *testing.B) {
	for _, count := range []int{1, 8, 32, 128, 512, 1023, 2047, 4096, 16384} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			s, ids := setupMoveContentsBatch(b, count)
			b.ReportAllocs()
			i := 0
			for b.Loop() {
				tx := s.BeginSnapshot(0)
				if ec := tx.MoveObject(ids[i%count], 0, 0); ec != types.E_NONE {
					b.Fatal(ec)
				}
				if ec := tx.Commit(); ec != types.E_NONE {
					b.Fatal(ec)
				}
				tx.Release()
				i++
			}
		})
	}
}
