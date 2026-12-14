package format

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func TestCheckpointHashesDuringSerialization(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out.db")
	values := []types.Value{types.NewWaif(0, 0)}
	s := store.NewStore()
	if err := s.Add(store.NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	payload := types.NewStr(strings.Repeat("x", checkpointBufferSize+1))
	prop := store.NewProperty(payload, 0, store.PropRead, false, true)
	if ec := s.DirectTxn().DefineProperty(0, "payload", prop); ec != types.E_NONE {
		t.Fatal(ec)
	}
	s.SetPendingFinalizations(values)
	c, err := BeginCheckpoint(path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Capture(s, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	passes := observeDatabaseHashes(t)
	if err := c.Serialize(); err != nil {
		t.Fatal(err)
	}
	want := map[string]int{path + ".tmp": 1}
	assertHashPasses(t, passes, want)
	if err := c.Publish(); err != nil {
		t.Fatal(err)
	}
	assertHashPasses(t, passes, want)
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	// Load verifies the sidecar against a fresh hash of all emitted bytes.
	assertCheckpointIdentities(t, path+".new", values)
}

func TestCheckpointRejectsTruncationAfterSerialization(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out.db")
	previous := []types.Value{types.NewWaif(9, 3)}
	writeWaifCheckpoint(t, path, previous)
	c, err := BeginCheckpoint(path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Capture(store.NewStore(), nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Serialize(); err != nil {
		t.Fatal(err)
	}
	if err := c.file.Truncate(0); err != nil {
		t.Fatal(err)
	}
	if err := c.Publish(); err == nil {
		t.Fatal("published truncated database")
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	assertCheckpointIdentities(t, path+".new", previous)
}
