package format

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestLoadDatabaseDistinguishesAbsentAndEmptyWaifSidecar(t *testing.T) {
	t.Run("matching identity", func(t *testing.T) {
		waifs := []types.Value{types.NewWaif(9, 3)}
		path := publicationFixture(t, filepath.Join(t.TempDir(), "checkpoint"), waifs)
		assertCheckpointIdentities(t, path, waifs)
	})

	t.Run("legacy missing sidecar", func(t *testing.T) {
		path := publicationFixture(t, filepath.Join(t.TempDir(), "checkpoint"), []types.Value{types.NewWaif(9, 3)})
		if err := os.Remove(path + waifIdentitySidecarSuffix); err != nil {
			t.Fatal(err)
		}
		database, err := LoadDatabase(path)
		if err != nil {
			t.Fatal(err)
		}
		if database.loadedWaifCount != 1 || len(database.PendingFinalizations) != 1 {
			t.Fatal("legacy WAIF definition did not load")
		}
	})

	t.Run("explicit empty sidecar with WAIF", func(t *testing.T) {
		path := publicationFixture(t, filepath.Join(t.TempDir(), "checkpoint"), []types.Value{types.NewWaif(9, 3)})
		if err := writeWaifIdentitySidecar(path+waifIdentitySidecarSuffix, path, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadDatabase(path); err == nil || !strings.Contains(err.Error(), "WAIF identity sidecar has 0 entries, database has 1 WAIF definitions") {
			t.Fatalf("LoadDatabase error = %v, want explicit WAIF identity count mismatch", err)
		}
	})

	t.Run("explicit empty sidecar with no WAIFs", func(t *testing.T) {
		path := publicationFixture(t, filepath.Join(t.TempDir(), "checkpoint"), nil)
		if err := writeWaifIdentitySidecar(path+waifIdentitySidecarSuffix, path, nil); err != nil {
			t.Fatal(err)
		}
		assertCheckpointIdentities(t, path, nil)
	})
}
