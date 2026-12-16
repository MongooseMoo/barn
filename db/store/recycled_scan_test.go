package store

import (
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestLowestFreeIDIncludesEarlierCheckpointHole(t *testing.T) {
	s := NewStore()
	for _, id := range []types.ObjID{0, 2, 3} {
		if err := s.Add(NewObject(id, 0)); err != nil {
			t.Fatal(err)
		}
	}
	s.AddRecycledSlot(1)
	if err := s.Recycle(2); err != nil {
		t.Fatal(err)
	}
	if got := s.LowestFreeID(); got != 1 {
		t.Fatalf("lowest reusable number = #%d, want checkpoint hole #1 before runtime recycle #2", got)
	}
}

func TestVisitRecycledObjectsAcrossSparseSegments(t *testing.T) {
	s := NewStore()
	ids := []types.ObjID{dirSegSize - 1, 3 * dirSegSize, 3*dirSegSize + 1}
	for _, id := range ids {
		obj := NewObject(id, 0)
		obj.recycled = true
		s.insertObjectLocked(obj)
	}
	s.insertObjectLocked(NewObject(3*dirSegSize+2, 0))
	s.AddRecycledSlot(3*dirSegSize + 3)

	var visited []types.ObjID
	s.VisitRecycledObjects(0, func(id types.ObjID) bool {
		visited = append(visited, id)
		return true
	})
	// Every hole, even in an unallocated segment, counts. The only live
	// object is followed by a recycled marker read from a checkpoint.
	if len(visited) != 3*dirSegSize+3 {
		t.Fatalf("visited %d holes", len(visited))
	}
	for i, got := range visited {
		want := types.ObjID(i)
		if want == 3*dirSegSize+2 {
			want++
		}
		if got != want {
			t.Fatalf("visit %d = #%d, want #%d", i, got, want)
		}
	}

	visited = nil
	s.VisitRecycledObjects(3*dirSegSize, func(id types.ObjID) bool {
		visited = append(visited, id)
		return false
	})
	if !slices.Equal(visited, ids[1:2]) {
		t.Fatalf("inclusive scan visited %v, want %v", visited, ids[1:2])
	}
}

func BenchmarkRecycledObjectScan(b *testing.B) {
	s := NewStore()
	const objectCount = 50_000
	for i := range objectCount {
		id := types.ObjID(i)
		obj := NewObject(id, 0)
		obj.recycled = i%100 == 0
		s.insertObjectLocked(obj)
	}
	b.Run("perID", func(b *testing.B) {
		for b.Loop() {
			n := 0
			for id := types.ObjID(0); id < objectCount; id++ {
				if s.DirectTxn().IsRecycled(id) {
					n++
				}
			}
			if n != objectCount/100 {
				b.Fatal(n)
			}
		}
	})
	b.Run("directory", func(b *testing.B) {
		for b.Loop() {
			n := 0
			s.VisitRecycledObjects(0, func(types.ObjID) bool {
				n++
				return true
			})
			if n != objectCount/100 {
				b.Fatal(n)
			}
		}
	})
}
