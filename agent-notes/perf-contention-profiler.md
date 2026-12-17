<!-- codex-stop: 01a27bcb-65fb-7433-8aef-40e126286c80 -->
- [x] Attribute invalidations to readers, writers and resources including WAIF fields. Classify observations without relaxing validation. | Evidence: TestContentionWAIF passed for value, same-value, membership, projection and whole-image losses, including exact reader and writer sites, with no literal map key. Each validation still rejected the stale commit.
- [x] Report unique retry cost, separate sole and shared dependencies, expose contention graph and early detection through existing diagnostics and CLI. | Evidence: TestContentionSharedRetry attributed a two-key retry to one pair and charged 123 ticks once. CLI reader filter and CPU reporting passed. In cp-tracked-4, cp-tracked-8 and cp-tracked-16, retry counts and discarded ticks matched runtime counters exactly.
- [ ] Measure scaling and overhead at 1, 2, 4, 8 and 16 cores on isolated Mongoose workloads with the same inputs.
- [ ] Verify accounting, isolation, conformance and bounded overhead. Publish, check CI and integrate the beneficial implementation.

# Goal
Explain which dependencies waste player and background work, including the distinction between observed changes and conservative invalidation.

## State
PR #2313 includes the verb pair and example task report. The first capture attributed 27 say retries and 790951 ticks to the shared external epoch without distinguishing SQLite operations. Added first reader and detached publisher attribution, stepped statement classes and row change evidence. Native SQLite checks passed for a read, zero-match update, insert, mixed batch and transaction controls. Counts were 3 read-only, 2 write-capable, 1 mixed, 5 epoch advances and 2 with row changes.
Implemented retry accounting at the two actual discard decisions. Existing optional paths identify ordinary property sites and writer versions. The saved 1000-player run had 314935 WAIF observations among 315341 stale keys, 3100 lost commits, and tracking off. Baseline process affinity trials at 16, 8 and 4 logical CPUs produced 277, 303 and 267 successes/s with 11, 0 and 0 failures respectively.

## Decisions and why
Extend the store census and command tools. Keep detailed tracking opt-in, report unknowns explicitly and leave production Mongoose untouched. Run the pinned isolation workflow on the PR.

## Surprises
Legacy path totals repeat the entire retry cost per stale key. Use Contention counters for unique totals. In five Windows BenchmarkContentionObserver samples the first instrumented build took 21363 ns median per publication plus stale reader, 74 allocations. Keeping binary WAIF identities, compact read positions and one bounded list per validation instead of a map reduced that to 15054 ns and 65 allocations. Tracking off took 10053 ns and 41 allocations in the second comparison. These times include the existing detailed diagnostics. Tracking stays opt-in.

## Next step
Finish the copied checkpoint measurements and verify the SQLite revision on CI. The previous revision passed 33 checks. The 16-core pilot found 247 runtime retries against 246 tracked. The difference was exactly the 9030470 ticks of a server_started attempt. Tracking now starts before the boot task. The corrected capture reconciled 218 retries and 26081455 ticks to 188 single-key and 30 multi-key attempts, no overflow. The pilot identified a heat read at #2700:commit_heat line 26 and write at line 33.
