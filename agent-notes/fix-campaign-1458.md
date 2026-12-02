<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Measure and repair the connection-manager and gauge contention | Evidence: alternating eight-way benchmark runs confirmed lookup 46.95 to 22.44 ns and gauge 116.418 to 3.788 microseconds, with no gauge allocations. The focused count regression passed ten runs.
- [ ] Publish, verify CI, merge and confirm issue disposition.

# Issue 1458

## Goal

Verify and reduce contention on measured connection and input paths.

## State

The queue lock protects routing from ingress, pending-line consumers, lane retirement, and every worker dequeue. The eight-way controlled input run attributed 1.53 seconds cumulative blocked time to the worker's lock and 205.17 milliseconds to the router's acquisition. Its manager read lock contributed 2.80 milliseconds. These are sampled blocked goroutine times, not elapsed command latencies. PR #1558 changes gauge publication and ownership and still sorts through ConnectedPlayers(true). It does not change the connection count path.

## Decisions and why

Use a read lock for connection lookup, listener information, and atomic player identity selection while processing input. Count the same uncanceled connections as ConnectedPlayers(true) without building its sorted lists. In ten interleaved samples at eight CPUs, lookup improved 52.20% and gauge reads improved 96.75%, both p < 0.001. Gauge allocations fell from five to zero. Normal input had no significant speed change (p = 0.280).

Keep the input-worker contention report open. Two lane-lock variants and a simpler retained-lock variant were measured on ordinary concurrent input and showed no improvement. The latter regressed 22.23% in the eight-way comparison against baseline. Those variants are excluded from the PR. The raw block profile and benchmark samples are retained in G:/barn-sol-campaign/evidence/1458.

## Next step

Publish using Refs #1458. Verify the checks, merge, and that #1458 remains open for the input-worker portion.
