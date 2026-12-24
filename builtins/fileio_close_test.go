package builtins

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/types"
)

func TestFileCloseWaitsForBufferAndDetachesHandle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "buffered")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	ctx := newTestExecution()
	setProgrammerWizard(ctx.Context, true)
	h := &mooFileHandle{id: 1, file: file, mode: "w-tn", regular: true}
	ctx.Session.runtime.files.handles[1] = h
	id := types.NewInt(1)
	payload := "pending buffered bytes"
	requireFileInt(t, builtinFileWrite(ctx, []types.Value{id, types.NewStr(payload)}), int64(len(payload)))
	if info, err := file.Stat(); err != nil || info.Size() != 0 {
		t.Fatalf("expected a buffered write, stat = %v, %v", info, err)
	}

	h.positionMu.Lock()
	closed := make(chan types.Result, 1)
	go func() { closed <- builtinFileClose(ctx, []types.Value{id}) }()
	deadline := time.After(time.Second)
	poll := time.NewTicker(time.Millisecond)
	defer poll.Stop()
	for {
		if _, _, visible := getFileHandle(ctx, id); !visible {
			break
		}
		select {
		case <-poll.C:
		case <-deadline:
			h.positionMu.Unlock()
			t.Fatal("close did not detach before waiting for the active operation")
		}
	}

	second := builtinFileClose(ctx, []types.Value{id})
	select {
	case <-closed:
		h.positionMu.Unlock()
		t.Fatal("close returned while an operation held the position lock")
	default:
		h.positionMu.Unlock()
	}
	if !second.IsError() || second.Error != types.E_INVARG {
		t.Fatalf("duplicate close = %v, want invalid handle", second)
	}
	select {
	case result := <-closed:
		requireFileInt(t, result, 0)
	case <-time.After(time.Second):
		t.Fatal("close did not finish after position lock release")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != payload {
		t.Fatalf("closed file = %q, %v, want %q", data, err, payload)
	}
}
