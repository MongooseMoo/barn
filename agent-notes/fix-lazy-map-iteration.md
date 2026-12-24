<!-- codex-stop: 01a29c56-289c-7c22-9697-8244c961552b -->
- [x] Resolve Barn #2420 in a worktree with regression coverage and timings | Evidence: focused types and vm tests passed, including both checkpoint formats. BenchmarkMapLoop results below.
- [ ] Push and open the PR against master
- [ ] Verify green checks and merge with two parents, confirm issue closure

# Goal
Avoid copying map columns for each loop. Preserve traversal speed, snapshot
order, suspension and checkpoints.

# State
The regression failed on master because vm/op_iter.go:16 built both columns
even for a single read. In the issue worktree the loop now retains its map.
Windows amd64 VM benchmark medians, three samples of three runs including
3000 map writes, measured in milliseconds per program.

| Program | Before | After |
| --- | ---: | ---: |
| 10000 first-entry breaks | 2070.85 | 5.75 |
| 30 full traversals | 11.61 | 9.30 |
| 30 indexed traversals | 13.19 | 9.01 |

# Decisions and why
Keep the map and position in existing locals. Frame scratch remembers the
tree path for sequential reads and is dispensable on restore. Native saves
use the next key or CLEAR. Legacy column and pair loads remain supported.

# Surprises
Seeking from the root on every read took 11.95 ms for full traversal.
Reusing the path brought this below baseline. The first ordered read still
builds the map's shared lookup tree if absent.

# Next step
Publish to master via a PR and follow required checks and the merge queue.
