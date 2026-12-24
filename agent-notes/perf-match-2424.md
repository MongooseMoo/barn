<!-- codex-stop: 01a29aac-365e-7020-9130-4ffff63b4596 -->
- [x] Resolve #2424 in an isolated Barn worktree and verify search results and performance. | Evidence: TestMatchSearchFirstBytes failed on all three z patterns before the change. Both TestMatchSearch tests and four rmatch tests passed after it.
- [ ] Push and open a PR against master closing #2424.
- [ ] Wait for green checks, merge through the queue and verify issue closure.

# Goal

Speed up ordinary match() searches without changing results. Scope is MongooseMoo/barn only.

# State

Implemented in barn-match-2424 from origin/master. Direct builtin medians
from BenchmarkMatchSearch on Windows amd64 with -benchtime=120ms -count=10
and benchstat, in microseconds per call on the issue's 7,936-byte subject.

| Pattern | Before | After |
| --- | ---: | ---: |
| zebra | 222.456 | 4.280 |
| z[a-z]*q | 223.390 | 4.266 |
| Alternation of zoo and zap | 318.437 | 3.764 |
| Three digits | 193.174 | 7.941 |

# Decisions and why

Reuse the first-byte analysis used by rmatch. Compare against the same
compiled expression on the full subject. Keep Go's existing literal prefix
search and preserve the input context needed by assertions.

# Surprises

The reported subject contains 42 repeatedly. Checking only the first byte
still took 188.8 microseconds for three digits. Testing up to two additional
mandatory runes skips those pairs while bounding work per candidate.

# Next step

Publish and use the repository merge queue with a merge commit after green CI.
