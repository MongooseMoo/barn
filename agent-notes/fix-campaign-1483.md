<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Reduce contention on integer random draws while preserving reseed contracts. | Evidence: Three focused Go test runs passed for integer ranges, reseed return and authority, entropy failure, independent generators, owned-stream refresh, and concurrent draws.
- [ ] Measure sequential and concurrent draws and verify focused race tests.
- [ ] Publish and verify exact-head PR CI.
- [ ] Verify two-parent queue merge and issue closure.

# Barn #1483 integer RNG contention

## Goal

Avoid serializing all integer and ANSI random draws on the mutex that protects reseeding.

## State

`random()`, ANSI random choices, and `reseed_random()` share `randomGenerator.mu`. The pinned Toast `src/numbers.cc` seeds only its integer generator from OS entropy and exposes no caller-supplied seed. Merged [PR #81](https://github.com/MongooseMoo/barn/pull/81) records the managed result of integer 0 and the separate `frandom()` and `random_bytes()` streams. Its deterministic vectors use private test injection to observe integer reseeding and entropy-failure preservation.

## Decisions and why

Publish seed and generation atomically after successful entropy reads, and retain the reseed mutex only around entropy access. Borrow ChaCha8 streams from a pool and lazily initialize each borrowed stream for the current generation with a unique privately derived seed. Preserve the first stream's seed vector and each owned stream's draw sequence. Pool eviction and concurrent checkout must not repeat a stream within a generation.

A draw which has already chosen a generation may finish during a reseed. Draws started after the reseed returns use the new generation. Concurrent reseeders serialize entropy access and publication. Failures publish no generation. No language-facing seed argument exists, and the tests retain exact comparisons on exclusively owned streams.

## Measurements

The ordinary integer draw benchmark on Windows amd64, Ryzen 9 5950X used three 450 ms runs per processor count. With one processor, the original median was 14.85 ns/draw and the pooled median was 27.29 ns/draw. With eight processors, the original median was 46.40 ns/draw and the pooled median was 4.17 ns/draw. Both implementations reported 0 B/op and 0 allocations/op. This measures the shared integer generator used by random and ANSI choices, outside builtin dispatch.

## Next step

Finish the focused race test and publish the independent pull request.
