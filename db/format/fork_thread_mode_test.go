package format

import (
	"bytes"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
)

// Toast runs a loaded fork in the thread mode its activation names, and every
// fork starts threaded.
func TestQueuedForkIsSavedThreaded(t *testing.T) {
	var out bytes.Buffer
	w := NewWriter(&out, store.NewStore().Snapshot())
	if err := w.writeActivationAsPI(task.Snapshot{}); err != nil {
		t.Fatal(err)
	}
	if err := w.w.Flush(); err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(out.String(), "\n"); lines[6] != "1" {
		t.Fatalf("thread mode line = %q in %q, want 1", lines[6], lines)
	}
}
