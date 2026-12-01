package builtins

import (
	"bufio"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func newStdinTestTask(id int64) *task.State {
	waiter := task.NewState(id, 7, 1000, 5)
	waiter.SuspendSeconds(-1)
	return waiter
}

func waitForStdin(t *testing.T, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatal("stdin wait did not complete")
		}
		time.Sleep(time.Millisecond)
	}
}

func stdinWakeValue(waiter *task.State) types.Value {
	waiter.Mu.RLock()
	defer waiter.Mu.RUnlock()
	return waiter.WakeValue
}

func TestProcessStdinDeliversInRegistrationOrder(t *testing.T) {
	reader, writer := io.Pipe()
	t.Cleanup(func() { _ = reader.Close(); _ = writer.Close() })
	stdin := NewProcessStdin(reader)
	first, second := newStdinTestTask(1), newStdinTestTask(2)
	if !stdin.ReadLineAsync(first) || !stdin.ReadLineAsync(second) {
		t.Fatal("could not register stdin waiters")
	}
	if _, err := io.WriteString(writer, "first\nsecond\n"); err != nil {
		t.Fatal(err)
	}
	waitForStdin(t, func() bool {
		return first.GetState() == task.TaskQueued && second.GetState() == task.TaskQueued
	})
	if got := stdinWakeValue(first); !got.Equal(types.NewStr("firstX")) {
		t.Errorf("first waiter = %v, want firstX", got)
	}
	if got := stdinWakeValue(second); !got.Equal(types.NewStr("secondX")) {
		t.Errorf("second waiter = %v, want secondX", got)
	}
}

type stdinStartReader struct {
	io.Reader
	started chan struct{}
}

func (r *stdinStartReader) Read(p []byte) (int, error) {
	if r.started != nil {
		close(r.started)
		r.started = nil
	}
	return r.Reader.Read(p)
}

func TestProcessStdinRetainsLineWhenWaiterIsKilled(t *testing.T) {
	reader, writer := io.Pipe()
	t.Cleanup(func() { _ = reader.Close(); _ = writer.Close() })
	started := make(chan struct{})
	stdin := NewProcessStdin(&stdinStartReader{Reader: reader, started: started})
	old, next := newStdinTestTask(1), newStdinTestTask(2)
	if !stdin.ReadLineAsync(old) {
		t.Fatal("could not register first waiter")
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("stdin read did not start")
	}
	old.Kill()
	if _, err := io.WriteString(writer, "input\n"); err != nil {
		t.Fatal(err)
	}
	waitForStdin(t, func() bool {
		stdin.mu.Lock()
		defer stdin.mu.Unlock()
		return !stdin.reading
	})
	if !stdin.ReadLineAsync(next) {
		t.Fatal("could not register second waiter")
	}
	_ = writer.Close()
	waitForStdin(t, func() bool { return next.GetState() == task.TaskQueued })
	if got := stdinWakeValue(next); !got.Equal(types.NewStr("inputX")) {
		t.Fatalf("next waiter = %v, want the retained inputX", got)
	}
}

func TestProcessStdinBoundsInputWithoutLosingNextLine(t *testing.T) {
	// Use a small limit and reader buffer to exercise chunking with ordinary
	// fixture data. The newline is included in the line's byte budget.
	reader := bufio.NewReaderSize(strings.NewReader("long line split across buffers\nhello\nend"), 16)
	for _, want := range []types.Value{
		types.NewErr(types.E_INVARG),
		types.NewStr("helloX"),
		types.NewStr("end"),
		types.NewErr(types.E_INVARG),
	} {
		if got := readBoundedStdinValue(reader, 6); !got.Equal(want) {
			t.Fatalf("read bounded line = %v, want %v", got, want)
		}
	}
}

func TestProcessStdinClearsDequeuedSlots(t *testing.T) {
	entries := []stdinWaiter{{task: newStdinTestTask(1)}, {task: newStdinTestTask(2)}}
	stdin := ProcessStdin{waiters: entries, reading: true}
	for i := range entries {
		if _, ok := stdin.nextWaiter(); !ok {
			t.Fatalf("waiter %d missing", i)
		}
		if entries[i] != (stdinWaiter{}) {
			t.Fatalf("dequeued slot %d retains %+v", i, entries[i])
		}
	}
}
