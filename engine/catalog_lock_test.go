package engine

import (
	"testing"
	"time"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestQueuedTaskQueriesUseUnfinishedIndexIndependently(t *testing.T) {
	const player types.ObjID = 7
	manager := NewTaskManager()
	reader := NewTask(1, player, 100, 5)
	reader.SetState(task.TaskSuspended)
	reader.SetReadingPlayer(player)
	manager.RegisterTask(reader)

	manager.mu.Lock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if got := manager.GetQueuedTasks(nil); len(got) != 1 || got[0] != &reader.State {
			t.Errorf("queued tasks = %v, want the suspended reader", got)
		}
		if got := manager.FindReadingTask(player); got != reader {
			t.Errorf("reading task = %v, want the suspended reader", got)
		}
	}()
	select {
	case <-done:
		manager.mu.Unlock()
	case <-time.After(time.Second):
		manager.mu.Unlock()
		<-done
		t.Fatal("unfinished-task queries waited for the main catalog lock")
	}
}

func TestCatalogContinuationRetainsStatementIndexScheduling(t *testing.T) {
	scheduler := newScheduler(1, func(*Task) bool { return false }, func(*Task) error { return nil })
	t.Cleanup(scheduler.Stop)
	now := time.Now()
	later := now.Add(time.Second)
	foreground := testTask(1, now)
	continuation := testTask(2, later)
	continuation.Mu.Lock()
	continuation.StmtIndex = 1
	continuation.Mu.Unlock()
	catalog := []*Task{foreground, continuation}

	if got := scheduler.NextWake(now, catalog); !got.Equal(later) {
		t.Fatalf("next wake = %v, want %v", got, later)
	}
	if got := scheduler.Ready(now, catalog); len(got) != 0 {
		t.Fatalf("ready before continuation deadline = %v", got)
	}
	if got := scheduler.Ready(later, catalog); len(got) != 1 || got[0] != continuation {
		t.Fatalf("ready at deadline = %v, want only the statement continuation", got)
	}
}
