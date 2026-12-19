Plan: "Your job: builtins that look slower because Barn scans the object database where Toast keeps a ready answer."

- [x] Measure the five builtins against Toast in isolation and on a 20000-slot database | `python scripts/bench_differ.py --corpus <scratch>/corpus.txt --repeats 5` and `--corpus <scratch>/scaled.txt --repeats 3` | Done when: before numbers recorded below | Evidence: State section, "Before".
- [x] Find why the 2026-12-18 corpus numbers were 100-1300x | bench_differ probes of max_object()/recycled_objects() after create_recycle + create_anon | Done when: cause shown on both engines | Evidence: Surprises section.
- [x] Scan the live bitmap in recycled_objects, the live objects only in locate_by_name, fold ASCII names without copying, build scan results from a reused id buffer, record a repeated next_recycled_object lookup once, and put Object validity/owner/name in its first cache line | edits in db/store and builtins | Done when: `go build ./...` passes | Evidence: build clean.
- [x] Unit tests for the new paths | `go test ./db/store -run "TestContainsASCIIFold|TestObjectIDsByNameSubstring|TestRepeatedRecycledLookup|Recycled" -count=1` | Done when: ok | Evidence: ok.
- [x] Package tests, vet, gofmt, race | `gofmt -l builtins db/store internal/dbtool`, `go vet ./builtins ./db/store ./internal/dbtool`, `go test ./builtins ./db/store ./internal/dbtool`, `go test -race ./db/store ./engine` | Done when: all clean | Evidence: gofmt empty, vet clean, staticcheck clean, golangci-lint 0 issues, all ok (race: store 15s, engine 115s).
- [x] After numbers | same bench_differ commands with `--barn-linux` before/after binaries interleaved, plus `go test ./builtins -bench BenchmarkObjectScanBuiltins` | Done when: after numbers recorded below | Evidence: State section, "After".
- [ ] PR | `gh pr create --repo MongooseMoo/barn --base master`, `gh pr merge <n> --repo MongooseMoo/barn --auto`, `gh pr checks <n> --repo MongooseMoo/barn --watch` | Done when: checks green

# Object-scan builtins vs Toast

## Goal
players, locate_by_name, recycled_objects, next_recycled_object and owned_objects cost the same order per call as Toast's.

## State
Toast (objects.cc) answers players() from its all_users list and scans its object array for the other four. Barn already keeps a cached player list; the other four scan the directory.

Before (bench_differ, conformance Test.db, isolated corpus, min ms, load ~80%): next_recycled_object Toast 64.38 / Barn 403.44 (960000 calls), locate_by_name 74.39 / 475.20 (98000), owned_objects 25.80 / 89.98 (100000), players 74.29 / 305.20 (1300000), recycled_objects 3.31 / 10.90 (40000).
Before (20000-slot corpus, 300 calls of the scans, 100000 of players/next): owned_objects Toast ~48 / Barn 270-565, recycled_objects ~27 / 166-176, locate_by_name ~110 / 181-223, next_recycled_object ~6.4 / 27-31, players ~5.0 / 19-20.

After (same runs, before/after binaries interleaved, load 48-60%, min ms, Toast in brackets):
- isolated: locate_by_name 364.80 -> 74.08 [62.48]; next_recycled_object 329.65 -> 188.47 [60.84]; owned_objects 70.30 -> 59.26 [24.83]; recycled_objects 9.06 -> 8.90 [2.98]; players 226.00 -> 235.01 [64.50] (unchanged within noise).
- 20000 slots: owned_objects 245.94 -> 131.38 [45.67]; recycled_objects 145.06 -> 53.11 [26.67]; locate_by_name 164.75 -> 112.01 [107.28]; next_recycled_object 25.26 -> 20.19 [6.39]; players 19.58 -> 19.78 [4.96].
- Other paths, same method: move 188-209 -> 152-161, chparents 336-340 -> 311-315, set_player_flag 82-85 -> 82, create_recycle 35.42 -> 32.78, #3.name reads 19.06 -> 19.23.
- Left: players() and next_recycled_object() do ~40 and ~85 ns of work in-process (builtins benchmark); the rest of their ~190 ns per call is the builtin call path, which costs ~105 ns for max_object() too (per-call.md). owned_objects is still ~3x Toast at 20000 slots: each live object's image is a cache miss on Barn's scattered copy-on-write images.

## Decisions and why
- recycled_objects walks the directory's live bitmap (as next_recycled_object already did) and checks only the candidate holes' images.
- locate_by_name walks live objects only and skips strings.ToLower when needle and name are both ASCII (ToLower changes only A-Z there); anything else keeps the old lowering.
- Results go through a pooled []ObjID, so a scan allocates only its result list: allocation on a large heap was GC cost per call.
- next_recycled_object records a lookup equal to the previous recorded one only once; validation replays each record against the store alone, so a duplicate checks nothing new. A loop of N calls kept N records and replayed all N at commit.
- Object field order: flags, recycled, anonymous, owner and name sit next to id. Object shrinks from 352 to 344 bytes.
- No owner or name column in the directory: coarse paths mutate published images in place (store_lifecycle, store_relationships, store_verbs), so a column would need upkeep at each such site.

## Surprises
- The 2026-12-18 corpus numbers (recycled_objects 1337x, locate_by_name 121x, players 100x) came from a Toast behaviour Barn lacks: Toast's create(parent, 1) calls db_make_anonymous(oid, last) (db_objects.cc:425, objects.cc:421), whose db_set_last_used_objid(last) drops the old top object number when it is recycled, one number per anonymous create. After the corpus's create_recycle (6000 x create+recycle) and create_anon (34000 anonymous creates), Toast is back at max_object() #7 with no recycled numbers; Barn is at #6007 with 6000. Minimal probe: o = create($nothing); recycle(o); create($nothing, 1); max_object() is o-1 on Toast and o on Barn; a later create() reuses o on Toast. Not fixed here (object mutation, another agent's area); reported to the coordinator.

## Next step
Open the PR and watch its checks.
