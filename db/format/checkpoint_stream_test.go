package format

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func TestCheckpointDigestIsOfTheFile(t *testing.T) {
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
	if err := c.Serialize(); err != nil {
		t.Fatal(err)
	}
	if err := c.Publish(); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	digest, err := DatabaseDigest(path + ".new")
	if err != nil {
		t.Fatal(err)
	}
	if digest != c.Digest() {
		t.Fatal("the digest is not that of the published file")
	}
	if got := c.Identities().Waifs; len(got) != 1 || got[0] != values[0].WaifIdentity() {
		t.Fatalf("WAIF identities = %v, want that of the saved WAIF", got)
	}
	assertCheckpointWaifs(t, path+".new", 1)
}

func TestCheckpointRejectsTruncationAfterSerialization(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out.db")
	publicationFixture(t, path, 1)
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
	assertCheckpointWaifs(t, path+".new", 1)
}
