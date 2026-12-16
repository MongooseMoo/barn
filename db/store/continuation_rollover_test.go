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
