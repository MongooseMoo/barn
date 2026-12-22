<!-- codex-stop: 01a29b6b-c6c4-7c10-b392-9c42efbd4682 -->
- [x] Reproduce prepend cost and add regressions. | Evidence: The baseline copied 500,499 previous bytes in 1,001 steps, lost the cached count on a Unicode prepend and failed TestRegisterPrepend.
- [x] Implement geometric growth at both ends with immutable aliases and symmetric character counting. | Evidence: The growth, branch, character count and concurrent writer tests passed under the race detector.
- [x] Batch eligible prepends in the VM while preserving interpreter boundaries. | Evidence: TestRegisterPrepend and TestDerivedMatchesCanonical passed under the race detector across tick budgets and quotas.
- [x] Verify concurrent use under the race detector, scaling through 100,000 operations and both engines on the original workload. | Evidence: Three focused amd64 race runs passed in types and vm. The 386 string tests also passed. Both engines returned the expected lengths for every sample.
- [x] Commit the follow-up locally in its own worktree. | Evidence: The implementation, tests and corpus are committed on perf/string-prepend in C:/Users/Q/code/barn-wt-prepend.
- [ ] Push perf/string-prepend and open a pull request against master.
- [ ] Follow the pull request checks through completion.

# Goal

Make repeated prepends linear in the number of bytes built and eliminate intermediate values inside eligible range batches.

## State

StrAppend now claims unused bytes at either end. The register loop recognizes terminal right self-add from ordinary addition followed by a store. It fills a private prefix backwards for changing chunks and builds invariant chunks once per batch after checking the quota for each iteration.

The table gives median milliseconds for five interleaved in-process evaluations per workload in WSL Debian. The corpus is scripts/testdata/string_growth.txt. The before and aligned directories under C:/Users/Q/code/barn-prepend-evidence contain the binaries, raw transcripts, results and fixture hashes from scripts/bench_differ.py. Each engine matched all 40 results in each comparison.

| Operations | Barn prepend before | Barn prepend after | Toast prepend | Barn append before | Barn append after | Toast append |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 1,000 | 0.55 | 0.02 | 0.11 | 0.04 | 0.02 | 0.10 |
| 10,000 | 12.91 | 0.11 | 1.89 | 0.30 | 0.12 | 1.72 |
| 20,000 | 46.84 | 0.24 | 5.53 | 0.56 | 0.21 | 4.95 |
| 100,000 | 1279.37 | 1.04 | 105.06 | 2.79 | 1.00 | 97.20 |

Outside the VM, BenchmarkStrAppendGrowth on Windows amd64 with one CPU measured median times of 1.26 ms for 20,000 prepends and 1.21 ms for appends. Each direction allocated 1,346,038 bytes in 20,024 allocations. Each unbatched concatenation still publishes a new immutable header.

## Decisions and why

Preserve exact size for a first concatenation. Claim unused space outside published byte ranges. Use the existing register loop and its quota, tick and publication boundaries.

## Surprises

The shared two-ended buffer would have added metadata to one-off concatenations. Exact-size values now carry their history in the presence of data and need no atomic boundaries until growth.

The first batch implementation slowed right appends. Building invariant chunks once per batch eliminated that regression. The initial header layout also misaligned the atomic character count on 386. Moving the new offset after the count restored alignment and the failing 386 test passed.

## Next step

Publish the follow-up for review and follow its CI results. The original issue was closed by the earlier allocation change.
