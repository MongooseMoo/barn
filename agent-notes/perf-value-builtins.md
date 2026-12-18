Plan: "builtins over lists, strings and maps. ... remove the extra work, biggest ratio first."
- [x] Measure baseline: `python scripts/bench_differ.py --corpus <scratch>/corpus.txt --repeats 5 --out <scratch>/before` | Done when report.md exists | Evidence: report written 2026-12-18 14:13, machine at 65% CPU from other sessions
- [x] Remove extra work in equal, list append fork, all_members, decode_binary, distance, relative_heading, parse_json: `go build ./types ./builtins` | Done when it builds | Evidence: builds; all_members two-pass count measured slower and was reverted
- [x] Test touched packages: `go test ./types ./builtins -count=1` | Done when both pass | Evidence: ok types 8.5s, ok builtins 48.8s; gofmt and go vet clean
- [x] Measure after: `python scripts/bench_differ.py --corpus <scratch>/corpus.txt --repeats 5 --out <scratch>/after` | Done when report.md exists and every value matches Toast | Evidence: runs final/before4/final2 at 22-41% load, all 25 workloads "match"; equal 639 -> 203/206 ns, decode_binary 689 -> 445/455, parse_json 2302 -> 1928/1964
- [ ] Open PR: `gh pr create --repo MongooseMoo/barn --base master` | Done when the PR exists with auto-merge queued and checks green

# Goal

Cut Barn's per-call cost for the list, string and map builtins measured slower
than Toast on 2026-12-18 (origin/builtin-bench-vs-toast per-call.md), keeping
Toast behaviour exactly.

# State

Changes made:
- `equal()`: the same string storage is equal at once (Toast utils.cc
  equality). A list caches a successful strict self-comparison in its
  finalizable word, so equal(l, l) walks l once; identity alone is not taken
  as equality because an element can be NaN (as maps already do, 185d02df).
- list append fork (`listappend`, `setadd`, VM append on a list another header
  already appended past): copy at exact size, as Toast's doinsert does for a
  shared list, instead of doubling capacity. The copy owns a fresh frontier, so
  growth from it stays amortized.
- `decode_binary()`: counts elements first; string runs slice one decoded copy.
- `distance()`: reads coordinates from the element slices.
- `relative_heading()`: result built with NewList2 (one allocation).
- `parse_json()`: decoder and reader come from a pool, as generate_json's encoder does.

# Surprises

- The workstation was at 65-68% CPU from other sessions throughout; bench_differ
  medians spread 2-4x from minimums. Use min ratios.
- substitute, distance, relative_heading, simplex_noise and generate_json
  corpus lines build list or map literals inside the timed loop; part of their
  per-call figure is VM literal construction.
- match/rmatch cost is Go's regexp engine (RE2 onepass/backtrack plus the
  submatch slice), not the result building, which already shares the unused
  group pair.

- all_members(): counting matches first to allocate the result once made it
  slower (two Equal passes cost more than the small growth allocations); reverted.
- Each reverse/listdelete/listappend/setadd result is a new ~2.7 KB list
  (24-byte Value against Toast's 16-byte Var); Barn pays allocation and GC
  for it where Toast frees by refcount. barn eval runs at the same
  DefaultGCPercent = 400 as serve (cmd/barn/main.go barnCommand.run -> execute).
- VM benchmarks (BenchmarkVM, 3 interleaved runs each, origin/master vs this
  branch): B/op identical in every workload, including list_append_10k; times
  within the +-8% noise of the loaded machine (unchanged builtin_abs moved as
  much as anything).

# Next step

Open the PR and watch checks.
