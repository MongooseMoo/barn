//go:build elle

package store

import (
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/types"
)

// Hold the installer without borrowing any lock from the store. B has to
// return, not merely install a pointer that no new reader can see.
func TestIndependentPublication(t *testing.T) {
	for _, point := range []string{"commit/first-image", "commit/before-visible", "commit/after-visible"} {
		t.Run(point, func(t *testing.T) {
			s := atomicityFixture(t, 4)
			mustDefine(t, s.DirectTxn(), 0, ":n", 0)
			w := types.NewWaif(0, 0).SetProperty("n", types.NewInt(0))
			early := s.BeginSnapshot(0)
			defer early.Release()
			a, b := s.BeginSnapshot(0), s.BeginSnapshot(0)
			for i, tx := range []*StoreTxn{a, b} {
				tid := int64(71 + i)
				s.PutTaskRow(tid, TaskRow{Status: TaskRowRunning})
				tx.ReadOwnTaskRow(tid)
				tx.StageTaskRow(tid, TaskRow{By: tid, Status: TaskRowFinished})
			}
			mustSet(t, a, 0, "n", 1)
			mustSet(t, a, 2, "n", 1)
			mustOK(t, a.SetWaifProperty(w, "n", types.NewInt(1)))
			mustSet(t, b, 1, "n", 1)
			held, resume := make(chan struct{}), make(chan struct{})
			var once atomic.Bool
			isolationprobe.SetPause(func(p string, _ []string) {
				if p == point && once.CompareAndSwap(false, true) {
					close(held)
					<-resume
				}
			})
			defer isolationprobe.SetPause(nil)
			start := func(tx *StoreTxn) <-chan types.ErrorCode {
				result := make(chan types.ErrorCode, 1)
				go func() { ec := tx.Commit(); tx.Release(); result <- ec }()
				return result
			}
			first := start(a)
			resumed := false
			defer func() {
				if !resumed {
					close(resume)
					<-first
				}
			}()
			select {
			case <-held:
			case <-time.After(5 * time.Second):
				t.Fatal("publisher missed pause")
			}
			second := start(b)
			select {
			case ec := <-second:
				requireNone(t, "disjoint commit", ec)
			case <-time.After(2 * time.Second):
				close(resume)
				resumed = true
				<-first
				<-second
				t.Fatal("disjoint commit waited for the stopped publisher")
			}
			if _, ok := s.TaskRow(72); ok {
				t.Fatal("B returned with a live task row")
			}
			middle := s.BeginSnapshot(0)
			defer middle.Release()
			wantA := int64(0)
			if point == "commit/after-visible" {
				wantA = 1
			}
			check := func(tx *StoreTxn, id types.ObjID, want int64) {
				t.Helper()
				v, ec := tx.PropertyValue(id, "n")
				if ec != types.E_NONE || !v.Identical(types.NewInt(want)) {
					t.Fatalf("at %d #%d.n = %v (%v), want %d", tx.readTS, id, v, ec, want)
				}
			}
			check(middle, 1, 1)
			check(middle, 0, wantA)
			check(s.DirectTxn(), 0, wantA)
			if v, ok := w.GetProperty("n"); !ok || v.Int() != wantA {
				t.Fatalf("live WAIF = %v, want %d", v, wantA)
			}
			// A later publication depends on B. It and a second ring's worth of
			// updates must finish without letting the held reader change its cut.
			for i := int64(2); i <= 132; i++ {
				c := s.BeginSnapshot(0)
				check(c, 1, i-1)
				mustSet(t, c, 1, "n", i)
				if i == 2 {
					mustSet(t, c, 3, "n", 1)
				}
				mustCommit(t, c)
				c.Release()
			}
			late := s.BeginSnapshot(0)
			defer late.Release()
			// A checkpoint requested during the stall must pin the completed cut,
			// even if materialization happens after another change to both images.
			checkpoint := make(chan *CheckpointCapture, 1)
			go func() { checkpoint <- s.CaptureCheckpoint([]types.Value{w}) }()
			deadline := time.Now().Add(5 * time.Second)
			for s.commitGate.Queued() == 0 {
				if time.Now().After(deadline) {
					t.Fatal("checkpoint did not queue behind the publisher")
				}
				runtime.Gosched()
			}
			close(resume)
			resumed = true
			requireNone(t, "first commit", <-first)
			capture := <-checkpoint
			defer capture.Close()
			if _, ok := s.TaskRow(71); ok {
				t.Fatal("A returned with a live task row")
			}
			fresh := s.BeginSnapshot(0)
			defer fresh.Release()
			for _, row := range []struct {
				tx        *StoreTxn
				x, z, dep int64
			}{{early, 0, 0, 0}, {middle, wantA, 1, 0}, {late, wantA, 132, 1}, {fresh, 1, 132, 1}} {
				check(row.tx, 3, row.dep)
				check(row.tx, 1, row.z)
				check(row.tx, 2, row.x)
				v, ok, ec := row.tx.WaifProperty(w, "n")
				if ec != types.E_NONE || !ok || !v.Identical(types.NewInt(row.x)) {
					t.Fatalf("at %d WAIF = %v (%v), want %d", row.tx.readTS, v, ec, row.x)
				}
				check(row.tx, 0, row.x)
			}
			next := s.BeginSnapshot(0)
			defer next.Release()
			mustSet(t, next, 0, "n", 2)
			mustOK(t, next.SetWaifProperty(w, "n", types.NewInt(2)))
			mustCommit(t, next)
			snapshot, rewrite, err := capture.Materialize()
			if err != nil {
				t.Fatal(err)
			}
			for id, want := range []int64{1, 132, 1, 1} {
				prop, ok := snapshot.Objects[types.ObjID(id)].Property("n")
				if !ok || prop.Value.Int() != want {
					t.Fatalf("checkpoint #%d.n = %v, want %d", id, prop, want)
				}
			}
			frozen := rewrite.Rewrite(w)
			if v, ok := frozen.GetProperty("n"); !ok || v.Int() != 1 || frozen != rewrite.Rewrite(w) {
				t.Fatalf("checkpoint WAIF = %v", v)
			}
		})
	}
}
