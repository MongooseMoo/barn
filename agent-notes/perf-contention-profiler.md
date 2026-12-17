<!-- codex-stop: 01a27bcb-65fb-7433-8aef-40e126286c80 -->
- [ ] Attribute invalidations to readers, writers and resources including WAIF fields. Classify observations without relaxing validation.
- [ ] Report unique retry cost, separate sole and shared dependencies, expose contention graph and early detection through existing diagnostics and CLI.
- [ ] Measure scaling and overhead at 1, 2, 4, 8 and 16 cores on isolated Mongoose workloads with the same inputs.
- [ ] Verify accounting, isolation, conformance and bounded overhead. Publish, check CI and integrate the beneficial implementation.

# Goal
Explain which dependencies waste player and background work, including the distinction between observed changes and conservative invalidation.

## State
Implemented retry accounting at the two actual discard decisions. Existing optional paths identify ordinary property sites and writer versions. The saved 1000-player run had 314935 WAIF observations among 315341 stale keys, 3100 lost commits, and tracking off. Baseline process affinity trials at 16, 8 and 4 logical CPUs produced 277, 303 and 267 successes/s with 11, 0 and 0 failures respectively.

## Decisions and why
Extend the store census and command tools. Keep detailed tracking opt-in, report unknowns explicitly and leave production Mongoose untouched. Run the pinned isolation workflow on the PR.

## Surprises
Current path totals repeat the entire retry cost per stale key.

## Next step
The 16-core tracked pilot found 247 runtime retries against 246 tracked. The difference is exactly the 9030470 ticks of a server_started attempt. The harness enables tracking at engine/mongoose_real_bench_test.go:1033 after starting that task at line 809. Handle transactions started before enablement and repeat the measurement. The focused store and CLI tests passed. The pilot identifies a heat read at #2700:commit_heat line 26 and write at line 33.
