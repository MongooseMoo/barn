<!-- codex-stop: 01a22da3-afd2-7781-9cfc-780318a3738e -->
- [x] Select one significant Barn performance issue | Evidence: #1235 is open and merged PR #1347 reports 24.4 KiB/op for the interleaved workload, up from 7.9 KiB/op before writer memoization.
- [x] Eliminate the repeated writer memo work and excess allocation while preserving exact snapshot and read-set behavior | Evidence: writer memo tests pass and the interleaved benchmark uses 8.11 KiB/op (from 24.02).
- [ ] Measure the fix against master and verify the pinned Elle histories.
- [ ] Publish one dedicated PR against master and verify its CI.

# Writer property memo allocation

## Goal

Finish Barn issue #1235 in its own PR. Leave the PR open.

## State

The Mongoose background physics capture attributed 8.83 CPU seconds to shared property memo lookup. PR #1347 made writer repeat reads fast but copied shared ancestry paths into a transaction-local slab and cleared those entries on every unrelated object privatization.

The first revision borrowed the shared path and kept unrelated entries. On six samples it cut the interleaved benchmark from 194.98 to 70.02 µs/op and from 24.02 to 16.37 KiB/op, but `storePropResolve` still accounted for 49.9% of its allocation profile. Focused writer, walk allocation, and renewal field tests pass with the pooled version.

Ten alternating Windows amd64 samples, Go 1.27.1 at one scheduler core, compared the empty-storage pool revision with master using benchstat. Interleaved readers and writers improved from 194.38 to 63.68 µs/op, 24.02 to 8.11 KiB/op, and 45 to 33 allocations/op. Repeat inherited reads in a writer improved from 133.70 to 80.48 ns/op and absent reads from 133.30 to 78.85 ns/op, both at zero allocations. Reader repeat hits moved from 141.4 to 143.8 ns/op. First reads across 64 receivers in a writer moved from 18.11 to 15.27 KiB/op, with no significant timing change. Raw samples are in `.tmp/paired-{base,candidate}-property.txt`.

## Decisions and why

Reuse the shared memo's immutable path after a writer has recorded the exact read set. Keep cached entries across unrelated privatizations and check whether any object on the path became private. Continue clearing the memo when a transaction can replace its read set or adopt live state.

Return the cleared memo storage from the winning `Release` call. Its documented contract ends access to the snapshot. Clearing references before pooling keeps object images, values and names out of the pool. Drop unusually wide walk buffers. The benchmark floor for current master will be established by rerunning both revisions with the same toolchain.

## Surprises

The first benchmark invocation passed the flag name as separate arguments in PowerShell. Quoting each complete test flag fixed the invocation.

## Next step

The paired real Mongoose workload is running locally against private copies of the repository's pinned goodput fixtures at one and 16 players. Publish the isolated branch and follow PR CI and pinned Elle evidence.
