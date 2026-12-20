package builtins

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func requireSymlink(t *testing.T, target, linkPath string) {
	t.Helper()
	if err := os.Symlink(target, linkPath); err != nil {
		if os.IsPermission(err) {
			t.Skipf("OS denied symlink creation (%s -> %s): %v", linkPath, target, err)
		}
		t.Fatalf("os.Symlink(%q, %q): %v", target, linkPath, err)
	}
}

func TestSqliteOpenConfinesSymlinks(t *testing.T) {
	t.Run("symlink file to existing outside file", func(t *testing.T) {
		t.Chdir(t.TempDir())
		for _, dir := range []string{"files", "sibling"} {
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		const sentinel = "outside-db-untouched"
		if err := os.WriteFile("sibling/secret.db", []byte(sentinel), 0o644); err != nil {
			t.Fatal(err)
		}
		requireSymlink(t, filepath.Join("..", "sibling", "secret.db"), filepath.Join("files", "escape.db"))

		ctx := sqliteWizardCtx()
		t.Cleanup(func() { sqliteCloseAllHandles(ctx) })
		res := builtinSqliteOpen(ctx, []types.Value{types.NewStr("escape.db")})
		if !res.IsError() || res.Error != types.E_INVARG {
			t.Fatalf("sqlite_open(symlink file) = flow %v err %v val %v, want E_INVARG", res.Flow, res.Error, res.Val)
		}
		got, err := os.ReadFile("sibling/secret.db")
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != sentinel {
			t.Fatalf("outside file modified: got %q, want %q", string(got), sentinel)
		}
	})

	t.Run("dangling symlink file to outside path", func(t *testing.T) {
		t.Chdir(t.TempDir())
		for _, dir := range []string{"files", "sibling"} {
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		requireSymlink(t, filepath.Join("..", "sibling", "created.db"), filepath.Join("files", "dangling.db"))

		ctx := sqliteWizardCtx()
		t.Cleanup(func() { sqliteCloseAllHandles(ctx) })
		res := builtinSqliteOpen(ctx, []types.Value{types.NewStr("dangling.db")})
		if !res.IsError() || res.Error != types.E_INVARG {
			t.Fatalf("sqlite_open(dangling symlink) = flow %v err %v val %v, want E_INVARG", res.Flow, res.Error, res.Val)
		}
		if _, err := os.Stat("sibling/created.db"); !os.IsNotExist(err) {
			t.Fatalf("outside target unexpectedly created: stat err = %v", err)
		}
	})

	t.Run("symlink parent directory to outside directory", func(t *testing.T) {
		t.Chdir(t.TempDir())
		for _, dir := range []string{"files", "sibling"} {
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		requireSymlink(t, filepath.Join("..", "sibling"), filepath.Join("files", "outside"))

		ctx := sqliteWizardCtx()
		t.Cleanup(func() { sqliteCloseAllHandles(ctx) })
		res := builtinSqliteOpen(ctx, []types.Value{types.NewStr("outside/evil.db")})
		if !res.IsError() || res.Error != types.E_INVARG {
			t.Fatalf("sqlite_open(symlink dir) = flow %v err %v val %v, want E_INVARG", res.Flow, res.Error, res.Val)
		}
		if _, err := os.Stat("sibling/evil.db"); !os.IsNotExist(err) {
			t.Fatalf("outside DB unexpectedly created: stat err = %v", err)
		}
	})

	t.Run("nested symlink directory to outside directory", func(t *testing.T) {
		t.Chdir(t.TempDir())
		for _, dir := range []string{"files", "files/deep", "sibling"} {
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		requireSymlink(t, filepath.Join("..", "..", "sibling"), filepath.Join("files", "deep", "escape"))

		ctx := sqliteWizardCtx()
		t.Cleanup(func() { sqliteCloseAllHandles(ctx) })
		res := builtinSqliteOpen(ctx, []types.Value{types.NewStr("deep/escape/evil.db")})
		if !res.IsError() || res.Error != types.E_INVARG {
			t.Fatalf("sqlite_open(nested symlink dir) = flow %v err %v val %v, want E_INVARG", res.Flow, res.Error, res.Val)
		}
		if _, err := os.Stat("sibling/evil.db"); !os.IsNotExist(err) {
			t.Fatalf("outside DB unexpectedly created: stat err = %v", err)
		}
	})

	t.Run("internal symlink directory inside files", func(t *testing.T) {
		t.Chdir(t.TempDir())
		for _, dir := range []string{"files", "files/inside"} {
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		requireSymlink(t, "inside", filepath.Join("files", "local"))

		ctx := sqliteWizardCtx()
		t.Cleanup(func() { sqliteCloseAllHandles(ctx) })
		res := builtinSqliteOpen(ctx, []types.Value{types.NewStr("local/app.db")})
		if !res.IsError() || res.Error != types.E_INVARG {
			t.Fatalf("sqlite_open(internal symlink dir) = flow %v err %v val %v, want E_INVARG", res.Flow, res.Error, res.Val)
		}
		if _, err := os.Stat("files/inside/app.db"); !os.IsNotExist(err) {
			t.Fatalf("DB unexpectedly created through internal symlink: stat err = %v", err)
		}
	})

	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		for _, existingTarget := range []bool{false, true} {
			name := "sidecar " + suffix
			if existingTarget {
				name += " existing outside"
			} else {
				name += " dangling outside"
			}
			t.Run(name, func(t *testing.T) {
				t.Chdir(t.TempDir())
				for _, dir := range []string{"files", "sibling"} {
					if err := os.Mkdir(dir, 0o755); err != nil {
						t.Fatal(err)
					}
				}
				const sentinel = "outside-sidecar-untouched"
				outsideTarget := filepath.Join("sibling", "pwn"+suffix)
				if existingTarget {
					if err := os.WriteFile(outsideTarget, []byte(sentinel), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				requireSymlink(t, filepath.Join("..", "sibling", "pwn"+suffix), filepath.Join("files", "victim.db"+suffix))

				ctx := sqliteWizardCtx()
				t.Cleanup(func() { sqliteCloseAllHandles(ctx) })
				res := builtinSqliteOpen(ctx, []types.Value{types.NewStr("victim.db")})
				if !res.IsError() || res.Error != types.E_INVARG {
					t.Fatalf("sqlite_open(symlink %s) = flow %v err %v val %v, want E_INVARG", suffix, res.Flow, res.Error, res.Val)
				}
				if existingTarget {
					got, err := os.ReadFile(outsideTarget)
					if err != nil {
						t.Fatal(err)
					}
					if string(got) != sentinel {
						t.Fatalf("outside target modified: got %q, want %q", string(got), sentinel)
					}
				} else if _, err := os.Stat(outsideTarget); !os.IsNotExist(err) {
					t.Fatalf("dangling outside sidecar target created: stat err = %v", err)
				}
			})
		}
	}
}

func TestSqliteOpenRejectsDSNInjection(t *testing.T) {
	t.Chdir(t.TempDir())
	// sqlite_open never creates files/ (Toast sqlite.cc:213-270).
	if err := os.Mkdir("files", 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := sqliteWizardCtx()
	t.Cleanup(func() { sqliteCloseAllHandles(ctx) })

	for _, raw := range []string{
		"inject.db?_pragma=user_version=42",
		"inject.db?vfs=unix-none",
		"inject.db?mode=memory",
		"inject\x00.db",
	} {
		res := builtinSqliteOpen(ctx, []types.Value{types.NewStr(raw)})
		if !res.IsError() || res.Error != types.E_INVARG {
			t.Fatalf("sqlite_open(%q) = flow %v err %v val %v, want E_INVARG", raw, res.Flow, res.Error, res.Val)
		}
	}
	if _, err := os.Stat(filepath.Join("files", "inject.db")); !os.IsNotExist(err) {
		t.Fatalf("DSN injection created files/inject.db: stat err = %v", err)
	}

	// Non-URI paths with '#' stay literal filenames inside files/.
	h := sqliteMustInt(t, sqliteMustResult(t, builtinSqliteOpen(ctx, []types.Value{types.NewStr("hash#name.db")})))
	if got := sqliteRunText(t, ctx, h, "CREATE TABLE t(x); INSERT INTO t VALUES (7); SELECT x FROM t"); got != "{{7}}" {
		t.Fatalf("query on hash#name.db = %s, want {{7}}", got)
	}
	if _, err := os.Stat(filepath.Join("files", "hash#name.db")); err != nil {
		t.Fatalf("files/hash#name.db missing: %v", err)
	}
}

func TestSqliteOpenMissingParentAndDirectoryFailCleanly(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll(filepath.Join("files", "existing_dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("files", "plain_file"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := sqliteWizardCtx()
	t.Cleanup(func() { sqliteCloseAllHandles(ctx) })

	for _, name := range []string{"missing_dir/test.db", "existing_dir", "plain_file/test.db", "."} {
		res := builtinSqliteOpen(ctx, []types.Value{types.NewStr(name)})
		if res.Flow != types.FlowException || res.Error != types.E_NONE {
			t.Fatalf("sqlite_open(%q) = flow %v err %v val %v, want E_NONE exception", name, res.Flow, res.Error, res.Val)
		}
	}
	if _, err := os.Stat(filepath.Join("files", "missing_dir")); !os.IsNotExist(err) {
		t.Fatalf("missing_dir unexpectedly created: %v", err)
	}
}

func TestSqliteOpenPreservesNativeLockingAndWALMode(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll(filepath.Join("files", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}

	ctx := sqliteWizardCtx()
	t.Cleanup(func() { sqliteCloseAllHandles(ctx) })

	for _, dbPath := range []string{"root.db", "sub/wal.db"} {
		t.Run(dbPath, func(t *testing.T) {
			h := sqliteMustInt(t, sqliteMustResult(t, builtinSqliteOpen(ctx, []types.Value{types.NewStr(dbPath)})))
			if got := sqliteRunText(t, ctx, h, "PRAGMA journal_mode=WAL"); got != `{{"wal"}}` {
				t.Fatalf("PRAGMA journal_mode=WAL = %s, want {{\"wal\"}}", got)
			}
			if got := sqliteRunText(t, ctx, h, "CREATE TABLE items(id INTEGER PRIMARY KEY, label TEXT); INSERT INTO items(label) VALUES ('alpha'), ('beta')"); got != "{}" {
				t.Fatalf("create/insert = %s, want {}", got)
			}
			if got := sqliteRunText(t, ctx, h, "SELECT id, label FROM items ORDER BY id"); got != `{{1, "alpha"}, {2, "beta"}}` {
				t.Fatalf("select = %s", got)
			}

			// A concurrent connection opened through the native OS VFS must see
			// the WAL-committed rows while Barn's handle remains open.
			peer, err := sql.Open("sqlite", filepath.Join("files", filepath.FromSlash(dbPath)))
			if err != nil {
				t.Fatalf("peer sql.Open: %v", err)
			}
			defer func() { _ = peer.Close() }()
			var count int
			if err := peer.QueryRow("SELECT count(*) FROM items").Scan(&count); err != nil {
				t.Fatalf("peer query under WAL: %v", err)
			}
			if count != 2 {
				t.Fatalf("peer count = %d, want 2", count)
			}
		})
	}
}
