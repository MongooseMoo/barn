package store

import (
	"maps"
	"runtime"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestVisitWaifCountsByClassMatchesWaifCountByClass(t *testing.T) {
	s := NewStore()
	live := []types.Value{
		types.NewWaif(57, 0), types.NewWaif(57, 0), types.NewWaif(61, 0),
		// 73 shares 57's shard.
		types.NewWaif(73, 0),
	}
	for _, w := range live {
		s.RegisterWaif(w.Class(), w)
	}
	got := map[types.ObjID]int{}
	s.visitWaifCountsByClass(func(class types.ObjID, n int) {
		if _, seen := got[class]; seen {
			t.Fatalf("class %d visited twice", class)
		}
		got[class] = n
	})
	want := s.WaifCountByClass()
	if !maps.Equal(got, want) || got[57] != 2 || got[61] != 1 || got[73] != 1 {
		t.Fatalf("visitWaifCountsByClass = %v, WaifCountByClass = %v", got, want)
	}
	runtime.KeepAlive(live)
}
