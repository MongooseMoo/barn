package store

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestRepeatedYieldPublishesToObservers(t *testing.T) {
	for _, mode := range []string{"alone", "read", "queue", "full", "killed", "resumed", "changed owner"} {
		t.Run(mode, func(t *testing.T) {
			s := NewStore()
			if err := s.Add(NewObject(0, 0)); err != nil {
				t.Fatal(err)
			}
			row := TaskRow{Status: TaskRowSuspended, Owner: 1, By: 5}
			version := s.PutTaskRow(5, row)
			tx := s.BeginSnapshot(0)
			defer tx.Release()
			tx.ReadOwnTaskRow(5)
			switch mode {
			case "read":
				s.TaskRow(5)
			case "queue":
				tx.ObserveTaskQueue()()
			case "full":
				s.SetTaskRowObserver(func([]PublishedTaskRow) {})
			case "killed":
				s.PutTaskRow(5, TaskRow{Status: TaskRowKilled})
			case "resumed":
				s.PutTaskRow(5, TaskRow{Status: TaskRowQueued, Value: types.NewInt(1)})
			case "changed owner":
				row.Owner++
			}
			tx.StageTaskRow(5, row)
			ec := tx.Commit()
			latest, _ := s.TaskRow(5)
			if mode == "killed" || mode == "resumed" {
				if ec != types.E_INVARG || !tx.ValidationFailed() || latest.Status == TaskRowSuspended {
					t.Fatalf("lost control change: %+v, %v", latest, ec)
				}
			} else if ec != types.E_NONE || (latest.Version == version) != (mode == "alone") || latest.Owner != row.Owner {
				t.Fatalf("version %d -> %+v, commit %v", version, latest, ec)
			}
		})
	}
}

func TestRepeatedYieldAcrossObjectCommit(t *testing.T) {
	for _, mode := range []string{"tracked", "read-only", "observed", "queue", "full", "owner", "killed", "resumed"} {
		t.Run(mode, func(t *testing.T) {
			s := taskRowStore(t)
			row := TaskRow{Status: TaskRowSuspended, Owner: 1, By: 5}
			v := s.PutTaskRow(5, row)
			var seen []PublishedTaskRow
			s.SetTaskSchedulingObserver(func(rows []PublishedTaskRow) { seen = append(seen, rows...) })
			tx := s.BeginSliceSnapshot(mode == "read-only")
			defer tx.ReturnSliceSnapshot()
			tx.ReadOwnTaskRow(5)
			if _, ec := tx.PropertyValue(0, "scratch"); ec != types.E_NONE {
				t.Fatal(ec)
			}
			writer := s.BeginSnapshot(0)
			defer writer.Release()
			switch mode {
			case "observed":
				writer.ReadTaskRow(5)
			case "queue":
				writer.ObserveTaskQueue()()
			case "full":
				s.SetTaskRowObserver(func(rows []PublishedTaskRow) { seen = append(seen, rows...) })
			case "owner":
				row.Owner++
			case "killed":
				s.PutTaskRow(5, TaskRow{Status: TaskRowKilled})
			case "resumed":
				s.PutTaskRow(5, TaskRow{Status: TaskRowQueued, Value: types.NewInt(1)})
			}
			if mode == "observed" || mode == "queue" {
				mustSet(t, writer, 0, "scratch", 2)
			} else {
				requireNone(t, "writer", writer.SetObjectName(0, "other field"))
			}
			requireNone(t, "writer commit", writer.Commit())
			if s.clock.Load() == tx.readTS {
				t.Fatal("writer did not advance the clock")
			}
			before, _ := s.SharedGateWait()
			tx.StageTaskRow(5, row)
			ec := tx.Commit()
			after, _ := s.SharedGateWait()
			latest, _ := s.TaskRow(5)
			switch mode {
			case "tracked", "read-only":
				if ec != types.E_NONE || tx.ReadOnlyFallback() || after != before || v != latest.Version || len(seen) != 0 {
					t.Fatalf("yield %v, grants %d, row %d -> %+v, events %v", ec, after-before, v, latest, seen)
				}
			case "full", "owner":
				if ec != types.E_NONE || latest.Version == v || latest.Owner != row.Owner || len(seen) != 1 || seen[0].TaskRow != latest {
					t.Fatalf("yield %v, published %+v, events %v", ec, latest, seen)
				}
			default:
				if ec != types.E_INVARG || !tx.ValidationFailed() || len(seen) != 0 {
					t.Fatalf("yield %v should have conflicted, events %v", ec, seen)
				}
			}
		})
	}
}

func BenchmarkRepeatedYieldAcrossObjectCommit(b *testing.B) {
	benchmarkOverlappingYield(b, false)
}

func BenchmarkRepeatedYieldConcurrentWriter(b *testing.B) {
	benchmarkOverlappingYield(b, true)
}

func benchmarkOverlappingYield(b *testing.B, concurrent bool) {
	s := NewStore()
	for _, id := range []types.ObjID{0, 1} {
		if err := s.Add(NewObject(id, 0)); err != nil {
			b.Fatal(err)
		}
	}
	row := TaskRow{Status: TaskRowSuspended, Owner: 1, By: 5}
	v := s.PutTaskRow(5, row)
	s.SetTaskSchedulingObserver(func([]PublishedTaskRow) {})
	names := [2]string{"one", "two"}
	if concurrent {
		stop := make(chan struct{})
		done := make(chan struct{})
		go func() {
			defer close(done)
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				if ec := s.DirectTxn().SetObjectName(1, names[i&1]); ec != types.E_NONE {
					b.Error(ec)
					return
				}
			}
		}()
		defer func() { close(stop); <-done }()
	}
	i := 0
	overlaps := 0
	b.ReportAllocs()
	for b.Loop() {
		tx := s.BeginSliceSnapshot(false)
		tx.ReadOwnTaskRow(5)
		if !tx.Valid(0) {
			b.Fatal("invalid root")
		}
		if !concurrent {
			// Force an independent publication inside every yield snapshot.
			if ec := s.DirectTxn().SetObjectName(1, names[i&1]); ec != types.E_NONE {
				b.Fatal(ec)
			}
			i++
		}
		tx.StageTaskRow(5, row)
		if s.clock.Load() != tx.readTS {
			overlaps++
		}
		if ec := tx.Commit(); ec != types.E_NONE {
			b.Fatal(ec)
		}
		tx.ReturnSliceSnapshot()
	}
	latest, _ := s.TaskRow(5)
	b.ReportMetric(float64(overlaps)/float64(b.N), "overlaps/op")
	b.ReportMetric(float64(latest.Version-v)/float64(b.N), "publications/op")
}

func BenchmarkRepeatedYield(b *testing.B) {
	s := NewStore()
	if err := s.Add(NewObject(0, 0)); err != nil {
		b.Fatal(err)
	}
	row := TaskRow{Status: TaskRowSuspended, Owner: 1, By: 5}
	s.PutTaskRow(5, row)
	b.ReportAllocs()
	for b.Loop() {
		tx := s.BeginSnapshot(0)
		tx.ReadOwnTaskRow(5)
		tx.StageTaskRow(5, row)
		if ec := tx.Commit(); ec != types.E_NONE {
			b.Fatal(ec)
		}
		tx.Release()
	}
}
