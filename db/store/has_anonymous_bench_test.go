package store

import (
	"fmt"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// numberedStore returns a store holding count live numbered objects #0..count-1
// and no anonymous object.
func numberedStore(tb testing.TB, count int) *Store {
	tb.Helper()
	s := NewStore()
	for i := range count {
		if err := s.Add(NewObject(types.ObjID(i), 0)); err != nil {
			tb.Fatal(err)
		}
	}
	return s
}

// BenchmarkHasAnonymousAtOrAbove measures the orphan-anonymous GC fast-path
// guard on a numbered directory that holds no anonymous object, called with the
// floor a task samples at start (NextAnonymousID).
func BenchmarkHasAnonymousAtOrAbove(b *testing.B) {
	for _, count := range []int{1000, 10000, 50000} {
		b.Run(fmt.Sprintf("objs=%d", count), func(b *testing.B) {
			s := numberedStore(b, count)
			minID := s.NextAnonymousID()
			b.ReportAllocs()
			for b.Loop() {
				if s.HasAnonymousAtOrAbove(minID) {
					b.Fatal("found an anonymous object")
				}
			}
		})
	}
}

// BenchmarkRefreshDirectRefs measures recomputing the direct-reference index
// entry of an object whose values hold no anonymous object or WAIF, the case
// of nearly every object a load or commit publishes.
func BenchmarkRefreshDirectRefs(b *testing.B) {
	for _, slots := range []int{0, 16} {
		b.Run(fmt.Sprintf("slots=%d", slots), func(b *testing.B) {
			s := NewStore()
			props := make(map[string]Property, slots)
			for i := range slots {
				props[fmt.Sprintf("p%03d", i)] = Property{value: types.NewInt(int64(i)), owner: 1, perms: PropRead, defined: true}
			}
			addLoaded(b, s, 1, nil, props)
			b.ReportAllocs()
			for b.Loop() {
				s.refreshDirectRefs(1)
			}
		})
	}
}
