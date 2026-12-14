package store

import (
	"context"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/types"
)

func TestTaskFinishOnCurrentSnapshotAvoidsCommitLocks(t *testing.T) {
	s := taskRowStore(t)
	s.PutTaskRow(7, TaskRow{Status: TaskRowRunning})
	published := recordTaskRows(s)
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	tx.ReadTaskRow(7)
	if _, ec := tx.PropertyValue(0, "scratch"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	tx.StageTaskRow(7, TaskRow{By: 7, Status: TaskRowFinished})
	s.commitMu.Lock()
	done := make(chan types.ErrorCode, 1)
	go func() { done <- tx.Commit() }()
	select {
	case ec := <-done:
		s.commitMu.Unlock()
		requireNone(t, "finish", ec)
	case <-time.After(5 * time.Second):
		s.commitMu.Unlock()
		<-done
		t.Fatal("own finish waited for the object commit lock on an unchanged snapshot")
	}
	if count, _ := s.SharedGateWait(); count != 0 {
		t.Fatalf("own finish took %d shared grants", count)
	}
	if _, ok := s.TaskRow(7); ok || len(*published) != 1 || (*published)[0].Status != TaskRowFinished {
		t.Fatalf("finished task still present = %v, publications = %v", ok, *published)
	}
}

func TestTaskFinishPreservesValidation(t *testing.T) {
	for _, kind := range []string{"kill", "observed by writer", "external", "canceled"} {
		t.Run(kind, func(t *testing.T) {
			s := taskRowStore(t)
			s.PutTaskRow(7, TaskRow{Status: TaskRowRunning})
			published := recordTaskRows(s)
			tx := s.BeginSnapshot(0)
			defer tx.Release()
			tx.ReadTaskRow(7)
			if _, ec := tx.PropertyValue(0, "scratch"); ec != types.E_NONE {
				t.Fatal(ec)
			}
			tx.StageTaskRow(7, TaskRow{By: 7, Status: TaskRowFinished})
			want, status := types.E_INVARG, TaskRowRunning
			switch kind {
			case "kill":
				status = TaskRowKilled
				s.PutTaskRow(7, TaskRow{Status: status})
			case "observed by writer":
				writer := s.BeginSnapshot(0)
				defer writer.Release()
				writer.ReadTaskRow(7)
				mustSet(t, writer, 0, "scratch", 2)
				requireNone(t, "writer", writer.Commit())
			case "external":
				tx.NoteExternalRead(s.ExternalWrites())
				s.BumpExternalWrites()
			case "canceled":
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				tx.SetCommitContext(ctx)
				want = types.E_INTRPT
			}
			if ec := tx.Commit(); ec != want || tx.ValidationFailed() != (want == types.E_INVARG) {
				t.Fatalf("finish = %v, validation failed = %v", ec, tx.ValidationFailed())
			}
			if row, ok := s.TaskRow(7); !ok || row.Status != status || len(*published) != 0 {
				t.Fatalf("unexpected publication: row %v, observer %v", row, *published)
			}
		})
	}
}

func TestTaskFinishWithResumeCarriesOnlyUnwrittenReads(t *testing.T) {
	s := taskRowStore(t)
	var observed []PublishedTaskRow
	s.SetTaskSchedulingObserver(func(rows []PublishedTaskRow) {
		observed = append(observed, rows...)
	})
	for _, id := range []int64{7, 8, 9} {
		s.PutTaskRow(id, TaskRow{Status: TaskRowSuspended})
	}
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	for _, id := range []int64{7, 8, 9} {
		tx.ReadTaskRow(id)
	}
	tx.StageTaskRow(7, TaskRow{By: 7, Status: TaskRowFinished})
	tx.StageTaskRow(8, TaskRow{By: 7, Status: TaskRowQueued, Value: types.NewInt(123)})
	next, published, ec := tx.CommitAndRenewCarryingReads()
	requireNone(t, "renewal", ec)
	defer next.Release()
	if !published || len(observed) != 1 || observed[0].ID != 8 || observed[0].Value.Int() != 123 {
		t.Fatalf("scheduler received %v, published %v", observed, published)
	}
	if count, _ := s.SharedGateWait(); count != 1 {
		t.Fatalf("mixed task publication took %d grants, want one", count)
	}
	if _, ok := next.ReadTaskRow(7); ok {
		t.Fatal("renewal carried a removed row")
	}
	if row, ok := next.ReadTaskRow(8); !ok || row.Status != TaskRowQueued {
		t.Fatalf("renewal missed the resume: %v", row)
	}
	s.RemoveTaskRow(9)
	next.StageTaskRow(10, TaskRow{Status: TaskRowRunning})
	if ec := next.Commit(); ec != types.E_INVARG || !next.ValidationFailed() {
		t.Fatalf("renewal lost the dependency on task 9: %v", ec)
	}
}

func BenchmarkCurrentTaskFinish(b *testing.B) {
	s := NewStore()
	for b.Loop() {
		s.PutTaskRow(7, TaskRow{Status: TaskRowRunning})
		tx := s.BeginSnapshot(0)
		tx.ReadTaskRow(7)
		tx.StageTaskRow(7, TaskRow{By: 7, Status: TaskRowFinished})
		if ec := tx.Commit(); ec != types.E_NONE {
			b.Fatal(ec)
		}
		tx.Release()
	}
}
