package store

import (
	"runtime"
	"sync/atomic"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func BenchmarkSnapshotEpochs(b *testing.B) {
	b.Run("SharedClock", func(b *testing.B) {
		s := NewStore()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				s.BeginSnapshot(0).Release()
			}
		})
	})
	b.Run("SliceClock", func(b *testing.B) {
		s := NewStore()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				s.BeginSliceSnapshot(false).ReturnSliceSnapshot()
			}
		})
	})
	b.Run("SeparateWriters", func(b *testing.B) { benchmarkSeparateWriters(b, false, false) })
	b.Run("SliceWriters", func(b *testing.B) { benchmarkSeparateWriters(b, true, false) })
	b.Run("SliceTaskWriters", func(b *testing.B) { benchmarkSeparateWriters(b, true, true) })
}

func benchmarkSeparateWriters(b *testing.B, pooled, finish bool) {
	s := NewStore()
	for i := range runtime.GOMAXPROCS(0) {
		id := types.ObjID(i)
		if err := s.Add(NewObject(id, 0)); err != nil {
			b.Fatal(err)
		}
		if ec := s.DirectTxn().DefineProperty(id, "n", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); ec != types.E_NONE {
			b.Fatal(ec)
		}
	}
	var workers atomic.Uint64
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		id := types.ObjID(workers.Add(1) - 1)
		tid := int64(id) + 1
		var n int64
		for pb.Next() {
			n++
			if finish {
				s.PutTaskRow(tid, TaskRow{Status: TaskRowRunning})
			}
			var tx *StoreTxn
			if pooled {
				tx = s.BeginSliceSnapshot(false)
			} else {
				tx = s.BeginSnapshot(0)
			}
			if finish {
				tx.ReadOwnTaskRow(tid)
				tx.StageTaskRow(tid, TaskRow{Status: TaskRowFinished, By: tid})
			}
			if ec := tx.SetPropertyValue(id, "n", types.NewInt(n)); ec != types.E_NONE {
				b.Error(ec)
			}
			if ec := tx.Commit(); ec != types.E_NONE {
				b.Error(ec)
			}
			if pooled {
				tx.ReturnSliceSnapshot()
			} else {
				tx.Release()
			}
		}
	})
}

// Concurrent transactions registering and releasing their read timestamps,
// spread across the reader pins. Each goroutine starts on its own pin
// and steps one timestamp per transaction, as tasks beginning at a clock other
// commits keep advancing do. Run with -cpu to vary the worker count.
func BenchmarkReadTSRegistryParallel(b *testing.B) {
	b.Run("BeginRelease", func(b *testing.B) {
		s := NewStore()
		var workers atomic.Uint64
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			g := workers.Add(1)
			ts := g<<32 | g
			for pb.Next() {
				s.BeginSnapshot(ts).Release()
				ts++
			}
		})
	})
	b.Run("RegisterDeregister", func(b *testing.B) {
		s := NewStore()
		var workers atomic.Uint64
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			g := workers.Add(1)
			ts := g<<32 | g
			for pb.Next() {
				s.readers.pin(uintptr(g), ts).epoch.Store(0)
				ts++
			}
		})
	})
}
