Plan: "Your job: server-information builtins. ... find the per-call work Barn does that Toast does not (for example building a constant string or list on every call), and remove it."
- [x] Baseline Go benchmark of each targeted builtin `go test ./builtins -run '^$' -bench BenchmarkServerInfoBuiltins` Done when ns/op and allocs are recorded for origin/master | Evidence: server_version 9664 ns/72 allocs, queue_info 209/3, threads 140/1, file_handles 139/1, waif_stats 902/2, getenv 737/5 (Windows, -cpu 1, median of 5 interleaved)
- [x] Remove the per-call work and test it `go test ./builtins ./db/store -count=1` Done when both pass and gofmt/vet are clean | Evidence: both ok; gofmt -l empty; go vet clean
- [x] Before/after in-process comparison with Toast `python scripts/bench_differ.py --corpus corpus.txt --repeats 5 --out <scratch>` Done when both reports exist with values matching Toast | Evidence: all 12 workloads match on both runs; net ns/call before -> after: server_version 8187 -> 140, queue_info 288 -> 169, threads 209 -> 133, file_handles 219 -> 127, waif_stats 841 -> 498, getenv 262 -> 180 (task_id 122 -> 116)
- [ ] Open the PR and queue it `gh pr create --repo MongooseMoo/barn --base master` Done when checks are green and auto-merge is set

# Server-information builtins vs Toast

## Goal
Cut the per-call cost Barn adds above a zero-argument builtin (task_id) for
server_version, queue_info, threads, file_handles, sqlite_handles, waif_stats,
pcre_cache_stats, connected_players, usage and getenv, measured 2026-12-18
(origin/builtin-bench-vs-toast, experiments/2026-12-18-builtin-bench-vs-toast).

## State
Changes made (builtins/system.go, tasks.go, threaded.go, fileio.go, pcre.go,
objects_hierarchy.go; db/store/waif_registry.go):
- server_version: buildinfo.Current() parsed the embedded build info
  (debug.ReadBuildInfo, 72 allocations) on every call; it is now read once.
- threads, file_handles: sort.Slice allocated per call; slices.Sort does not.
- queue_info(): no dedupe map or intermediate slices when nobody is connected.
- waif_stats: counts come per class from each shard after its sweep instead of
  a per-waif callback into a Go map, empty shards are not swept, and the MOO
  map is built once instead of MapSet per class.
- pcre_cache_stats: one allocation per entry list (NewList2).
- threads, file_handles: return at once when the table is empty;
  ConnectionManager.ConnectedPlayers sorts with slices.SortFunc (no allocation).
- getenv: printable-ASCII values without '~' skip the byte copy and builder.

## Decisions and why
- usage(): NewSmallList for the load averages raised bytes per call (6-slot
  holder), so it was reverted; usage stays as it was.
- NewMap (types) dominates what remains of waif_stats; it is the shared map
  constructor and not changed here.

## Surprises
- The workstation was at 76% CPU (other agents) during the first measurements.

## Measured (bench_differ, Test.db, net ns/call = min minus loop_baseline, 5 repeats; workstation CPU 53-94% from other agents)
| builtin | Toast | Barn before | Barn after |
|---|---|---|---|
| task_id (reference) | 27 | 122 | 116 |
| server_version | 56 | 8187 | 140 |
| queue_info | 39 | 288 | 169 |
| threads | 38 | 209 | 133 |
| file_handles | 38 | 219 | 127 |
| sqlite_handles | 36 | 139 | 133 |
| waif_stats | 239 | 841 | 498 |
| pcre_cache_stats | 42 | 153 | 146 |
| connected_players | 50 | 132 | 124 |
| getenv | 141 | 262 | 180 |
| usage | 2167 | 3009 | 2906 |

Left slower above the call path:
- waif_stats (+382 over task_id): 16 locked registry shards are visited per call (Toast keeps a class-count table), and types.NewMap builds the two-key map.
- usage: sysinfo and getrusage take about 2.4 us of the call inside WSL (Go profile); Toast makes the same two calls. The rest is the call path and four list allocations.

## Next step
Open the PR and queue it.
