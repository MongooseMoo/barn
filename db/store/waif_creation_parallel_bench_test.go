package store

import (
	"sync/atomic"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func BenchmarkWaifCreationParallel(b *testing.B) {
	for _, tc := range []struct {
		name    string
		classes bool
	}{{"same_class", false}, {"separate_classes", true}} {
		b.Run(tc.name, func(b *testing.B) {
			s := NewStore()
			var workers atomic.Int64
			b.ReportAllocs()
			b.RunParallel(func(pb *testing.PB) {
				var class types.ObjID
				if tc.classes {
					class = types.ObjID(workers.Add(1))
				}
				for pb.Next() {
					s.RegisterWaif(class, types.NewWaif(class, 0))
				}
			})
		})
	}
}
