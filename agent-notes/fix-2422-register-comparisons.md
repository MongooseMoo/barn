<!-- codex-stop: 01a29b42-b230-71b1-b04f-8bed16c07a68 -->
- [x] Resolve #2422 in an isolated worktree and verify the comparison and retry paths. | Evidence: TestRegisterComparisons, TestRegisterTypeFailure and TestDerivedMatchesCanonical passed in barn-2422.
- [ ] Commit and publish a PR to MongooseMoo/barn master closing #2422.
- [ ] Confirm green checks, merge through the queue and verify issue closure.

# Goal

Run counted-loop comparisons in registers and stop retrying unsupported operands for the current loop. Preserve retry after a tick boundary.

# State

All six noninteger cases failed the batching test before the change. The retry test also failed. Both now pass. On Windows amd64, BenchmarkRegisterComparisons with three samples of three runs each measured median milliseconds per million comparisons as follows.

| Operation | Before | After |
| --- | ---: | ---: |
| Object equality | 119.24 | 25.31 |
| Float equality | 131.63 | 26.63 |
| Error equality | 123.24 | 22.04 |
| String equality | 128.67 | 31.80 |
| String ordering | 135.37 | 32.45 |
| List equality | 136.57 | 35.32 |
| Integer equality | 15.63 | 15.50 |

# Decisions and why

Use the VM's comparison semantics and preserve the existing integer path. Exercise the reported loop directly and compare against canonical dispatch.

# Surprises

Before the fix vm/derived.go:269 lost the noninteger failure reason and vm/vm.go:1214 tried again on the next back edge. The loop now remembers unsupported operands until the range ends. A tick boundary still permits another batch.

# Next step

Publish and merge with the repository's MERGE queue after CI. No deployment or companion changes.
