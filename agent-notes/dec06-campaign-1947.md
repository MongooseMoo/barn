<!-- codex-stop: 01a24dbe-d938-7e52-aff1-7e6fa6aab265 -->
- [x] Verify and optimize server_version | Evidence: existing zero-argument return moved before metadata work in builtins/system.go.
- [x] Run focused tests and benchmark | Evidence: PASS, ok github.com/MongooseMoo/barn/builtins 2.960s. Benchstat 111.378 µs to 8.443 µs, p=0.000, n=10.
- [x] Commit changes and draft PR text | Evidence: branch commit titled Return server version before building metadata.

# Barn #1947

## Goal
Optimize server_version with unchanged behavior.

## State
The implementation returns the build string before touching runtime metadata for the zero-argument form. The registered-dispatch benchmark checks each return against the keyed string lookup.

## Decisions and why

Moving the existing branch keeps build metadata acquisition and argument-taking code on their existing paths.

## Surprises

The Windows/amd64 benchmark baseline was 735 allocs/op, one more than the Linux/amd64 baseline in the issue. Both comparisons show a reduction of 662 allocations per call.

## Next step

The coordinator can publish and enqueue the branch.

## PR draft

Title: Return server version before building metadata

Closes #1947.

`server_version()` returns the build string before enumerating features or creating metadata lists. The benchmark exercises registered dispatch and checks the returned string against `server_version("string")`.

The focused `TestServerVersion` run passed. With Go 1.27.1 on Windows/amd64, a Ryzen 9 5950X, one CPU and ten 200 ms samples per version, benchstat measured these changes:

| Metric | Before | After |
| --- | ---: | ---: |
| Time per call | 111.378 µs | 8.443 µs |
| Bytes per call | 67.541 KiB | 4.891 KiB |
| Allocations per call | 735 | 73 |
