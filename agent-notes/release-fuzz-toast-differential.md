Plan: lead's brief (scratchpad brief-fuzz-toast-differential.md): "resolve the open nightly fuzz issues #2206, #2205, #2177, #2143, #1207, #1144 ... Reproduces and is a Barn bug: ... fix Barn. ... fault in the fuzz harness ...: fix the harness ... No longer reproduces: name the commit or PR that fixed it ..., add the input to the seed corpus".

- [x] Reproduce every member input of the six issues on master with `uv run --no-project --python 3.12 python scripts/fuzz_differential.py .tmp/fzd/corpus/1144 .tmp/fzd/corpus/1207 .tmp/fzd/corpus/2143 .tmp/fzd/corpus/2177 --barn-linux .tmp/fzd/barn_linux --out .tmp/fzd/rerun-master`; Done when per-issue match/diverge counts are in this note | Evidence: Findings table below (2177 4/4 match, 2143 2/2, 1207 11/13, 1144 19/94 with 72 diverging)
- [x] Fix #1207 (^/$ range bounds on an empty map) with a failing test first: `go test ./vm -count=1`; Done when TestEmptyMapRangeBoundIsNone fails on master and passes, and all 13 #1207 members match on the oracle | Evidence: test failed with 6 cases on master; after fix `ok github.com/MongooseMoo/barn/vm 26.414s`; .tmp/fzd/rerun-1207-fixed counts {match: 13}, exit 0
- [x] Record the PRs that fixed #2177 and #2143 and add their inputs as seeds: `go test ./vm -run 'FuzzSourceExecution/issue-21' -count=1 -v`; Done when the seeds pass and the fixing commits are named here | Evidence: issue-2143-1..2 and issue-2177-1..4 PASS, `ok github.com/MongooseMoo/barn/vm 0.470s`; #2177 fixed by PR #2147 "Preserve E_VARNF in the scalar range-add fast path" (merged 2026-12-13), #2143 by PR #2138 "Return Toast's unchecked distance() square root" (merged 2026-12-13)
- [x] Fix #2206 (callers() under the eval tool's root): `go test ./internal/dbtool ./builtins ./engine -count=1`; Done when a failing test passes and every callers() member matches on the oracle | Evidence: TestEvalFileRootsInputsInEmergencyMode and 3 updated eval tests failed on master, now `ok internal/dbtool 3.804s`, builtins/engine/task/types/cmd/barn/cmd/moo ok; .tmp/fzd/rerun-callers {match: 4}, exit 0
- [x] Fix #2205/#1144 function_info() catalog comparison in the harness: `uv run --no-project --python 3.12 python -m unittest scripts/test_fuzz_differential.py`; Done when the zero-argument catalog is excluded with a stated reason, named function_info(name) stays compared, and the tests pass | Evidence: scripts/fuzz_differential.py CATALOG_CALL excludes "function_info(): builtin catalog"; test_builtin_catalog keeps function_info("abs") compared; `python -m unittest discover -s scripts -p test_fuzz_differential.py` Ran 59 tests OK (the module form cannot import bench_differ, discover is the form CLAUDE.md names)
- [x] Reproduce and classify the other #1144 producers (crypt(), index, SQLite diagnostics) on the oracle: `uv run --no-project --python 3.12 python scripts/fuzz_differential.py <reduced probes> --barn-linux .tmp/fzd/barn_linux --out .tmp/fzd/<name>`; Done when each has its cause with evidence and a fix or a stated reason it cannot be fixed in Barn | Evidence: .tmp/fzd/probes-json3-out (generate_json inf: Toast E_INVARG / Barn E_FLOAT, embedded key Toast "inf.0|float"); .tmp/fzd/sqlver C program on Debian SQLite 3.40.1 reproduces every Toast SQLite message, the same calls on modernc SQLite 3.54.1 give Barn's after an eager schema read; crypt("ee1") random salt per toaststunt src/crypto.cc bf_crypt; causes and fixes in Findings
- [x] Rerun all members with the final Barn and harness: `uv run --no-project --python 3.12 python scripts/fuzz_differential.py .tmp/fzd/corpus/1144 .tmp/fzd/corpus/1207 .tmp/fzd/corpus/2143 .tmp/fzd/corpus/2177 --barn-linux .tmp/fzd/barn_linux --out .tmp/fzd/rerun-final`; Done when every remaining divergence is explained in this note | Evidence: .tmp/fzd/rerun-final2 (after reverting the lazy-schema change): 113 loaded, 54 excluded, 42 match, 17 diverge, all 17 in the #1144 lane and all SQLite library-version messages explained under "The rest of #1144"; #1207, #2143, #2177 lanes all match
- [x] Write the PR draft and commit: `git commit` with named paths; Done when the note has "PR draft" and git status shows nothing of mine uncommitted | Evidence: PR draft below; committed with the revert of the lazy-schema change

# release-fuzz-toast-differential

Task note for resolving ToastDifferential nightly issues #2206, #2205, #2177, #2143, #1207, #1144 before v1.0.0.

## Goal

For each issue: reproduce every reported member input on current master against the Toast oracle, then fix Barn, fix the harness, or name the change that fixed it; keep the inputs as seed corpus.

## State

- Worktree branch release/fuzz-toast-differential at master dcc15779.
- Downloaded all 89 ToastDifferential failure artifacts linked from the six issues (all still retained) into .tmp/fzd/<run>/ (8.6 GB, gitignored).
- Signatures checked: sha256("ToastDifferential|divergence|<class>") gives each issue's marker:
  - #1144 = "toast value / barn value" (retired class since the producer split)
  - #1207 = "toast raised E_TYPE / barn raised E_RANGE"
  - #2143 = "toast raised E_FLOAT / barn raised E_TYPE"
  - #2177 = "toast raised E_VARNF / barn raised E_VARNF"
  - #2205 = "toast value / barn value from function_info()"
  - #2206 = "toast value / barn value from callers()"
- Every divergent row of those classes across the 89 artifacts (distinct sources): #1144 class 94, #1207 13, #2143 2, #2177 4. Written as Go string corpus files under .tmp/fzd/corpus/<issue>/ for a rerun.
- Latest nightly artifact (run 50258226148, 2026-12-18 16:32Z): 18 divergences = 17 function_info() + 1 callers(); plus 88 unknown and 6 aborted-on-barn (Toast "*Suspended*" vs Barn timeout or result; not one of these six classes).

## Findings

### Rerun of every member on master dcc15779 (local WSL Toast 2.8.0_7 at 03af4fa, sha256 61dd1799...; CI builds the same ref, sha256 3be16096... differs only in embedded build path)

`uv run --no-project --python 3.12 python scripts/fuzz_differential.py .tmp/fzd/corpus/{1144,1207,2143,2177} --barn-linux .tmp/fzd/barn_linux --out .tmp/fzd/rerun-master` (113 programs, 3 excluded verb_cache_stats):

| issue | members | match now | still diverge |
|---|---|---|---|
| #2177 | 4 | 4 | 0 (fixed by PR #2147, merged 2026-12-13) |
| #2143 | 2 | 2 | 0 (fixed by PR #2138 / 1bace5e4, merged 2026-12-13) |
| #1207 | 13 | 11 | 2 |
| #1144 (all value/value) | 94 (3 excluded) | 19 | 72 |

#1144's 72 by producer: function_info() 49 (#2205), callers() 2 + add 1 + conditional 1 (all callers() rows, #2206), variable 17 (SQLite diagnostic strings in the generated program's sqllog), crypt() 1, index 1.

### #1207: ^ and $ as range bounds on an empty map (Barn bug)

Toast execute.cc EOP_FIRST/EOP_LAST push `none` (TYPE_NONE = 6) for an empty map in every context, and OP_RANGE_REF orders the bounds with compare() (utils.cc: different types order by type code), so none sorts after INT/OBJ/ERR and before FLOAT/STR. Barn vm/op_index.go executeIndexMarker pushes integer fallbacks 1/0 for range bounds of an empty map, and the map range paths reject TYPE_NONE as an invalid key type.

Oracle probes through the differential (`.tmp/fzd/probes1207-out`): Toast `[][^..E_RECMOVE]` => [], `m = []; m[$..3]` => [], `[][^..#-1]` => [], `[][$..E_PERM]` => []; Barn raised E_RANGE for all four. `[][1.0..^]` [], `[][^..1.0]`/`[][^.."a"]` E_RANGE, range assignment with none E_RANGE, list bounds E_TYPE: both engines agree.

The two remaining #1207 members both reach this: `m[s..o][^..E_RECMOVE]` (empty map from a reversed range, then none..ERR) and `task_local()[...$...]`.

Fix (Barn): vm/op_index.go executeIndexMarker pushes types.Unbound (Toast's none) for ^/$ on an empty map as a range bound too (the integer 1/0 fallback is gone); mapRangeBoundMismatch (vm/op_index.go) is Toast's OP_RANGE_REF/EOP_RANGESET bound check (only a list or map bound is E_TYPE), used by the range read and range assignment; executePushRef rejects only list/map keys (Toast OP_PUSH_REF), so a none key is looked up and gives E_RANGE; setAtIndex (vm/collection_helpers.go) gives E_RANGE for a none key (Toast origin/master OP_INDEXSET); OP_GET_VAR (vm/vm.go) pushes an unbound compiler temporary instead of raising E_VARNF, because index and range assignments keep their index/bounds in temporaries where Toast keeps them on the stack (before this, `m = []; m[^] = 1` raised a nameless E_VARNF).

Oracle (pinned Toast) after the fix, `.tmp/fzd/probes-set2-out`: 8/8 match (nested ref, nested range assignment, range assignment, reads). `m = []; m[^] = 1` and `[][^..$]`: the pinned Toast 03af4fa panics (COMPARE: Invalid value type / none map key); Toast origin/master (ae914a7) gives E_RANGE for both, which Barn now returns.

Tests: TestEmptyMapRangeBoundIsNone (vm/empty_map_marker_test.go) failed on master (6 of its cases: E_RANGE instead of [] and the reversed-range fuzz input), passes now. TestOrderedMapRangeOps and TestMapRangeWorkloadRetainsIndependentMaps pinned `[][^..$]` = [] (Barn's own choice where the pinned Toast panics); they now use `m[$..3]` = [], which the oracle returns. `go test ./vm -count=1`: ok 26.4s. Both #1207 members are seeds vm/testdata/fuzz/FuzzSourceExecution/issue-1207-*; differential over all 13 #1207 members: 13 match, exit 0.

### #2177 and #2143: no longer reproduce

- #2177 (E_VARNF names rett instead of t): fixed by PR #2147 "Preserve E_VARNF in the scalar range-add fast path" (merged 2026-12-13). All 4 members match the oracle on master. Seeds vm/testdata/fuzz/FuzzSourceExecution/issue-2177-1..4; value regression "fuzz input 2177" in vm/varnf_value_test.go (passes).
- #2143 (distance() overflow: Toast E_FLOAT, Barn E_TYPE): fixed by PR #2138 "Return Toast's unchecked distance() square root" (merged 2026-12-13; regression "issue 2136 fuzz input" in builtins/math_edges_test.go). Both members match on master. Seeds issue-2143-1..2.

### #2206: callers() under the eval tool's root (Barn bug in the eval tool)

internal/dbtool EvalSession documents that it evaluates "the way Toast's emergency mode does", but engine.Runtime.Eval rooted each input like a networked ";" command (engine/eval.go prepareIntrinsicEval: verb "", caller = player), and builtins/tasks.go builtinCallers appended the ";" wrapper rows. Toast's emergency mode runs each input with run_server_program_task(NOTHING, "emergency_mode", ..., wizard, ...) (server.cc emergency_mode): one ordinary activation {#-1, "emergency_mode", wizard, #-1, wizard}.

Oracle transcripts (bench_differ lanes, .tmp/fzd/lanes2206 and lanes-renumber): top level `{player, this, caller, verb, caller_perms(), length(callers())}` Toast {#3, #-1, #-1, "emergency_mode", #-1, 0}, Barn {#3, #-1, #3, "", #3, 2}; callers() Toast {}, Barn 2 rows; inside eval() Toast {bf_eval row, emergency_mode row}, Barn 4 rows; a verb called from the input sees {{#-1, "emergency_mode", #3, #-1, #3}} on Toast. Inside eval()'d code player/this/caller/verb/caller_perms() already matched.

Fix (same design as the parked automatic PR #2207, rebuilt on current master, whose callers() code has since been rewritten): engine.Runtime.SetEmergencyMode (engine/eval.go), set only by dbtool.NewEvalSession; task.State.EmergencyMode; prepareIntrinsicEval names the root "emergency_mode" with caller #-1; builtins/tasks.go isRootEvalFrame does not treat an emergency root as a ";" root (it is reported as an ordinary frame) and callers() from the root itself is {}; caller_perms() of the root is #-1. The server's ";" path never sets the flag.

The issue's program is seed issue-2206-callers-under-eval. PR #2207 is superseded by this branch.

### #2205 and the function_info() part of #1144: the builtin catalog (harness)

All 49 function_info() rows of the #1144 class and #2205 call function_info() with no argument (rg over .tmp/fzd/corpus/1144: every match is `function_info()`). The zero-argument form lists every registered builtin: Toast in registration order (run_gc, gc_stats, is_member, ...), Barn sorted by name (builtins/signatures.go prepareFunctionInfo) and including builtins stock Toast lacks (parse_ast, spellcheck, wasm_*, ...). The harness already refuses to compare programs that call a Barn-only builtin (exclusion's oracle_missing, PR #1132); the catalog is the same difference seen through one call, so matching the order alone would not end it. Per the #1144 comment of 2026-12-05 all 237 shared builtins have identical descriptors.

Decision: exclude the zero-argument call with the reason "function_info(): builtin catalog" (scripts/fuzz_differential.py CATALOG_CALL, checked in exclusion() after oracle_missing). function_info("name") stays compared. PR #2139's test asserted function_info() stays eligible (an agent's "retain ordinary coverage" choice, agent-notes/sol-dec11-2129-cache-followup.md, not a recorded Q decision); that assertion now names function_info("abs") instead.

### The rest of #1144: crypt(), the "index" row (generate_json) and SQLite diagnostics

- crypt() (1 row, `return crypt("ee1");`): Toast's bf_crypt (src/crypto.cc) draws a random two-letter salt when there is one argument or the salt is shorter than 2 characters; Barn does the same (`crypt("x")` twice gives two hashes with bin/moo). Not a Barn bug: the harness compared a random value. Fix: scripts/fuzz_differential.py random_salt_crypt() excludes "crypt(): random salt" for a call with one argument, a spliced argument, or a string-literal salt shorter than 2; crypt with a longer or computed salt stays compared (test_random_salt_crypt).
- "index" row (old F00047): the program generates JSON from `{{5, inf.0}}` (SQLite parse of "322E3235"). Toast: yajl_gen_double returns yajl_gen_invalid_number for NaN/inf (src/dependencies/yajl/yajl_gen.c) and bf_generate_json raises E_INVARG for any generator failure (src/json.cc); a float map key is value_to_literal text (generate_key), so an infinite key is "inf.0" (embedded: "inf.0|float"). Barn builtins/json.go formatJSONFloat returned E_FLOAT, and the embedded key path raised it too. Oracle (.tmp/fzd/probes-json3-out, set_thread_mode(0) + `sqlite_query(db, "SELECT 1e999")`): value E_INVARG on Toast, E_FLOAT on Barn; embedded value same; embedded key Toast `{"inf.0|float":1}`, Barn E_FLOAT; plain key both `{"inf.0":1}`. Fix: formatJSONFloat returns E_INVARG; memberName writes a non-finite key as its literal + "|float". Test TestGenerateJSONNonFiniteFloats (builtins/json_nonfinite_test.go) failed 3 of 4 cases on master, passes.
- SQLite diagnostics (17 rows, the "variable" producer: sqlite_query/sqlite_execute return SQLite's message as a value in the program's sqllog). Cause: SQLite library version, not fixable in Barn. Evidence: the same C-API call sequence (open, sqlite3_limit, prepare_v2/step, errmsg) on both libraries (.tmp/fzd/sqlver: sqlver.c built against Debian's libsqlite3 3.40.1, the library the pinned Toast links (ldd); gover/main.go and gover2/main.go on modernc.org/sqlite v1.63.0 = SQLite 3.54.1, Barn's). 3.40.1 gives every Toast string; 3.54.1 with Barn's open sequence (gover2: `PRAGMA cache_size` first, as builtins/sqlite.go does) gives every Barn string: "too many columns on u", "no such table: t", "VIEWs and/or subqueries nested too deep", "no such table: u". The two libraries also read the schema at different times: 3.40.1 only for a statement that needs it (after `SELECT 1`, a limit still applies to the later schema read: "SQL logic error"), 3.54.1 at every first prepare ("no such table: u").
  - Correction (this session): I first called Barn's open-time `PRAGMA cache_size` (which reads the schema before any limit) a Barn bug and made the schema lazy with `PRAGMA writable_schema = RESET` (later squashed out of the branch). That matched Toast for a first statement that names a table (LIMIT_VDBE_OP 2 "out of memory", LIMIT_COLUMN 0 "malformed database schema ..."), but broke the existing Toast-passing conformance case sqlite_limit_length_applies_to_the_connection (`make conformance-k K='sqlite or json'`: 1 failed, 326 passed), because 3.54.1 then reads the schema under LIMIT_LENGTH 3 for `SELECT 'ab'` where 3.40.1 never reads it. No Barn behaviour on 3.54.1 passes both, so the change is reverted (builtins/sqlite.go and sqlite_limit_conversion_test.go are master's again, TestSQLiteOpenLeavesSchemaUnread deleted) and the two SQLite conformance cases were dropped from the suite branch before publication. Seeds issue-1144-sqlite-expr-depth-limit, -vdbe-op-limit and -length-limit keep three of the inputs.
  - Open decision (lead/Q): these rows end only if Barn embeds SQLite 3.40.1 (Barn uses SQLITE_DBCONFIG_FP_DIGITS, new in 3.52), the oracle links 3.54.1, or the harness stops comparing SQLite's message strings.

Rerun with the final branch (`.tmp/fzd/rerun-final2`, 113 programs): 54 excluded (function_info() catalog 50, crypt random salt 1, verb_cache_stats 3), 59 compared, 42 match, 17 diverge, all 17 SQLite library-version messages in the #1144 lane. No row that matched on master diverges.

### Conformance (suite branch release/barn-fuzz-toast-differential, worktree C:/Users/Q/barn-work/suite-barn-fuzz-toast-differential)

Three new cases in builtins/json.yaml: generate_json_infinite_float_value, _embedded_types, _key_embedded_types. Pinned WSL Toast (`make conformance-toast K='generate_json_infinite or sqlite_open_leaves_schema'`): all pass. Barn origin/master (built to /tmp/barn-master-1144, same managed command): the three fail (E_FLOAT). Barn this branch (`make conformance-k`): the three pass.

## Surprises

- SQLite 3.40.1 and 3.54.1 differ in when the schema is read, so neither an eager nor a lazy schema read in Barn matches Toast under every sqlite_limit.
- Python's sqlite3 module is not a usable proxy for the C API's messages: on 3.53.1 it reported "SQL logic error" where the C calls on 3.54.1 give the specific message.

## Next step

Lead: decide the SQLite library-version class (14 rows) and publish the PR below.

## PR draft

Title: Resolve the ToastDifferential nightly divergences (#2206, #2205, #2177, #2143, #1207, #1144)

Body:

Every member input of the six issues was rerun on the pinned Toast oracle and this branch (scripts/fuzz_differential.py over the 113 distinct divergent programs from the 89 failure artifacts).

Barn changes:
- ^ and $ as range bounds on an empty map push Toast's none, so `[][^..E_RECMOVE]` and `m[$..3]` on an empty map return [] (vm/op_index.go, vm/collection_helpers.go, vm/vm.go). (#1207)
- `barn eval` / the differential's Barn lane roots each input in Toast's emergency_mode activation: callers() at top level is {}, caller and caller_perms() are #-1, verb is "emergency_mode" (engine/eval.go, builtins/tasks.go, internal/dbtool). The server's ";" path is unchanged. Supersedes #2207. (#2206)
- generate_json raises E_INVARG for NaN and infinite floats, and writes an infinite embedded-types map key as its literal ("inf.0|float"), as Toast's yajl generator does (builtins/json.go).

Harness changes (scripts/fuzz_differential.py):
- function_info() with no argument is not compared: Barn lists its builtins by name and includes builtins stock Toast lacks, which the harness already excludes when called directly. function_info("name") stays compared. (#2205, the function_info() rows of #1144)
- crypt() with a random salt (one argument, a spliced argument, or a literal salt shorter than 2) is not compared; both engines draw a random salt there.

No longer reproducing: #2177 (fixed by #2147) and #2143 (fixed by #2138); their inputs are now seeds.

Checked:
- New Go tests failed on master and pass: TestEmptyMapRangeBoundIsNone, TestEvalFileRootsInputsInEmergencyMode, TestGenerateJSONNonFiniteFloats. `go test ./vm ./builtins ./engine ./internal/dbtool` pass; seeds issue-1144-*, issue-1207-*, issue-2143-*, issue-2177-*, issue-2205-*, issue-2206-* pass under FuzzSourceExecution.
- `python -m unittest discover -s scripts -p test_fuzz_differential.py`: 60 tests OK.
- Differential rerun of all members: 54 excluded (function_info() catalog 50, crypt random salt 1, verb_cache_stats 3), 42 match, 17 diverge. The 17 are SQLite's own messages under sqlite_limit, which differ between SQLite 3.40.1 (the pinned Toast's Debian library) and 3.54.1 (modernc.org/sqlite v1.63.0): the same C-API calls on each library give exactly Toast's and Barn's strings.
- Three new conformance cases (moo-conformance-tests branch release/barn-fuzz-toast-differential, builtins/json.yaml) pass on the pinned WSL Toast and on this branch and fail on master; all 165 json.yaml cases pass on this branch.

Fixes #2206
Fixes #2205
Fixes #2177
Fixes #2143
Fixes #1207

## Seed inputs removed (team lead, 2026-12-18)

CI's fuzz red-green check (scripts/fuzz_red_green.py:46-47) requires each added testdata/fuzz input to fail on the base commit. FuzzSourceExecution only checks Barn alone, so all 15 issue-* inputs pass on master (checked by replaying each in a worktree at origin/master). They are removed; the divergences they recorded are Toast-vs-Barn and are covered by the Go tests and suite cases named above.
