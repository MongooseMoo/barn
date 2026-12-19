# Release issue 986: SQLite builtins against Toast

## Goal

Fix MongooseMoo/barn #986 ("builtins/sqlite: 17 differences from Toast found by
generated and directed probes") before v1.0.0, or record what remains and why.

## State

No Barn source change. All 17 directed items are fixed on origin/master
(dcc15779) and pinned; one difference outside the 17 rows remains and cannot be
fixed inside this repository.

### Earlier work (all merged)

- #1038: the 17 items (builtins/sqlite.go, builtins/sqlite_raw.go,
  builtins/sqlite_handle_order.go, internal/floattext), item 3 as its own commit.
- #1084: generated SQLite programs carry SQLite results into the outcome; 1,200
  generated programs left one SQLite difference (signed C-int sqlite_limit args).
- #1644: that conversion fixed (builtins/sqlite_limit_conversion_test.go).
- #2088: note only; recorded the effective bind-variable limit difference and a
  one-platform prototype of a regenerated modernc SQLite.

### Verified this turn (2026-12-18)

- Go: `go test ./builtins -run "Sqlite|SQLite" -count=1` on dcc15779:
  `ok github.com/MongooseMoo/barn/builtins 2.039s`. Covers the items in
  builtins/sqlite_toast_parity_test.go (e.g. LIMIT_VARIABLE_NUMBER = 250000 at
  :181-182, typeof binding of E_PERM/list/obj at :162).
- Managed conformance, suite origin/main 0698b8f (detached worktree
  C:/Users/Q/barn-work/suite-986-run, toastcore submodule initialised),
  `make conformance-toast` / `make conformance-k` with
  K='sqlite_toast_parity or sqlite_execute_int_bind' (capability_admission kept):
  - Toast (/root/src/toaststunt/build-release/moo, ToastStunt 2.8.0_7, sha256
    61dd1799d82f75e33cb9c42fe48bd1966199ad83fda2f6298e3a7f872cc613dd):
    `27 passed, 2 skipped, 14906 deselected, 1 warning in 317.38s`
  - Barn (rel-986/bin/barn linux build of dcc15779, sha256
    dd6757b428bbd263daaafb91dde518ba86e6507eb6ab1acf00785fab4716dbee):
    `27 passed, 2 skipped, 14906 deselected, 1 warning in 304.05s`
  - The 2 skips on both are the 32-bit-only cases (engines are 64-bit).
  - Fixture: suite src/moo_conformance/_db/Test.db, 2035 bytes, sha256
    1a3f23ebb549e02ccf5341668425118fcdc935b977096add87bc2a8ef29d408e.
  - JUnit: /root/rel986/toast.xml, /root/rel986/barn.xml (WSL Debian).

- Resumed 2026-12-18 after a session restart: origin/master moved to
  9b7b687e; `git diff --stat dcc15779 origin/master` over builtins/sqlite.go,
  builtins/sqlite_raw.go, builtins/sqlite_handle_order.go, internal/floattext
  and go.mod is empty, so the results above still hold for current master.

### What remains: effective SQLite bind-variable limit

- `go run ./cmd/moo -e 'set_thread_mode(0); db = sqlite_open(":memory:"); return {sqlite_limit(db, "LIMIT_VARIABLE_NUMBER", -1), sqlite_query(db, "SELECT typeof(?32766)"), sqlite_query(db, "SELECT typeof(?32767)")};'`
  on dcc15779: `=> {250000, {{"null"}}, "variable number must be between ?1 and ?32766"}`.
  Stock Toast returns `{{"null"}}` for ?32767 and accepts up to ?250000
  (#2088's note, agent-notes/sol-dec10-986.md).
- Cause: Toast returns sqlite3_limit of the linked library
  (git show origin/master:src/sqlite.cc, sqlite.cc:623); Debian's libsqlite3
  3.40.1 is built with SQLITE_MAX_VARIABLE_NUMBER=250000. Barn's modernc
  driver is generated with `const SQLITE_MAX_VARIABLE_NUMBER = 32766`
  (modernc.org/sqlite@v1.63.0/lib/sqlite.go:4016). The newest release,
  v1.64.0, has the same line (lib/sqlite.go:4016), and modernc.org/libsqlite3
  v1.17.0 (newest) also has 32766. Barn already reports Toast's 250000 and
  clamps the connection to the compiled bound (builtins/sqlite_raw.go:507-518,
  :537-545).
- Why not fixable in Barn: the bound is compile-time; above 32767 SQLite widens
  ynVar (Expr.iColumn) from 16 bits, so raising FaLimit[9] past 32766 in the
  generated code would overflow expression nodes. The fix is a regenerated
  driver with -DSQLITE_MAX_VARIABLE_NUMBER=250000 for every target Barn builds
  (Windows, Linux amd64, darwin/linux arm64). That is an upstream modernc
  change (gitlab.com/cznic/libsqlite3 generator + sqlite driver release); a
  patch and Linux-amd64-only prototype exist from #2088 (see its note). No
  such release exists as of v1.64.0.

## Decisions and why

- No Barn code change: every one of the 17 rows passes the unchanged
  Toast-green tests on Barn; brief says do not invent a change when Barn passes.
- No new Go regression test: sqlite_toast_parity_test.go and
  sqlite_limit_conversion_test.go already cover the rows; the suite YAMLs pin
  them server-side.
- No new conformance test for ?32767: it depends on the Debian SQLite build,
  not ToastStunt code, and a Toast-green/Barn-red test would turn every Barn PR
  red until the upstream driver ships.
- Generated-sample criterion: #1084 ran 1,200 generated programs (only
  difference then fixed by #1644); #2088 ran 1,024 bounded generated
  comparisons, Barn = Toast. The nightly fuzz ToastDifferential issues touching
  SQLite programs (#2143, #2177) diverge on E_VARNF naming / *Aborted* vs
  E_MAXREC, owned by #2142 / PR #2147, not by SQLite builtins. No fresh
  unrestricted 1,000-program SQLite differential was run this turn.

## Surprises

- Background `nohup ... &` inside `wsl --exec bash -lc` dies when the wsl
  process exits; run the managed command in the foreground of a background
  shell task instead.

## Next step

- Upstream: modernc libsqlite3 generator build with
  SQLITE_MAX_VARIABLE_NUMBER=250000 for all targets, then a Barn PR pinning it
  plus the ?250000/?250001 boundary conformance case. Needs Q's order to
  publish upstream.

## PR draft

No Barn PR: nothing to change. If Q wants the issue updated, a comment draft:

Title: (comment on #986) SQLite parity status on master dcc15779

All 17 rows pass unchanged on master: managed run of sqlite_toast_parity.yaml
and sqlite_execute_int_bind.yaml with capability_admission gave 27 passed,
2 skipped (32-bit only) on stock Toast 2.8.0_7 and on Barn. One difference
remains outside the 17 rows: Barn's modernc SQLite is compiled with
SQLITE_MAX_VARIABLE_NUMBER = 32766 (still so in modernc.org/sqlite v1.64.0),
so `?32767`..`?250000` fail on Barn and work on Toast's Debian libsqlite3.
That needs a regenerated upstream driver. The issue stays open for that.
