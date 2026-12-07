<!-- codex-stop: 01a24dbe-b376-7a02-8acc-0866a185e419 -->
- [x] Implement Barn #1937 | Evidence: command/matcher.go returns from the scan on a second distinct exact ID and retains fixed-size match state.
- [x] Verify focused regression and benchmark | Evidence: PASS, ok github.com/MongooseMoo/barn/command 4.029s, with 10 samples per workload.

# Goal

Fix Barn #1937.

# State

The command matcher keeps the first exact and prefix object IDs and records prefix ambiguity. It scans inventory followed by room contents and returns immediately on the second distinct exact ID. The duplicate-alias and duplicate-object regression covers both exact and partial matches and verifies exact precedence after two distinct prefix matches.

# Decisions and evidence

The optimization preserves Barn's name and alias classification and uses fixed-size state for match results. Contents retrieval still allocates the returned object ID slice. The benchmark uses the production ParsePlayerCommand entry point with setup outside the timer and checks AMBIGUOUS every iteration. Both versions ran on Windows amd64, Ryzen 9 5950X, with 10 samples at 100 ms per size. Benchstat reported:

| Objects | Before | After | Time change | Bytes per command before → after |
| ---: | ---: | ---: | ---: | ---: |
| 128 | 27.44 µs | 20.67 µs | -24.66% | 3.195 → 1.203 KiB |
| 1,024 | 427.6 µs | 165.2 µs | -61.36% | 32.820 → 8.203 KiB |
| 8,192 | 17.592 ms | 1.397 ms | -92.06% | 317.45 → 64.23 KiB |

`go test ./command -run '^TestMatchObjectCountsDistinctObjects$' -bench '^BenchmarkParsePlayerCommandSharedPrefix$' -benchmem -benchtime=100ms -count=10`

# Next step

Coordinator publishes, checks CI and merges.

# Draft PR body

Closes #1937.

Track the first exact and prefix object IDs while scanning inventory and room contents. Repeated aliases and repeated appearances of the same object count once, and the scan returns AMBIGUOUS as soon as it finds a second distinct exact match.

The focused matcher regression passed. Over ten Windows amd64 samples per room size, median `look lamp` latency decreased from 27.44 µs to 20.67 µs at 128 matching objects, from 427.6 µs to 165.2 µs at 1,024, and from 17.592 ms to 1.397 ms at 8,192. At 8,192, memory allocated per command decreased from 317.45 KiB to 64.23 KiB.
