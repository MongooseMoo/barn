<!-- codex-stop: 01a2627b-688e-7ed1-932b-637e861e4800 -->
- [ ] Identify and measure the original B8 rows on matched Barn and pinned Toast.
- [ ] Verify any optimization through tick, VM holdout, and checkpoint coverage.
- [ ] Record each row against the 1.2× threshold and draft the delivery.

## Goal

Resolve the remaining B8 tight-loop costs while preserving observable VM behavior.

The baseline parsed 50/50 probes for each engine with equal values. On the original rows its Barn/Toast ratios were 1.40× list index, 1.69× property access, 2.08× integer arithmetic, 1.86× float arithmetic and 2.08× nested loops. The compiler already emits a fused range check and cursor advance. The first experiment batches the existing scalar addition loop sequence, with the original three checked ticks per body iteration and fallback before any budget or preemption boundary.

The first candidate reached 0.13× integer arithmetic, 0.16× float arithmetic, and 0.16× nested loops. It regressed the unrelated list and property rows. A negative-pattern memo still left the list row slower, so the next variant probes just the two possible addition positions before calling the recognizer. The original matched holdout's baseline `map_index_set_1M` failed with E_MAXREC under the fixture's one-second budget. Rerun all holdouts with an identical larger benchmark-only budget on both arms. The failed cohort remains in `.tmp/b8-matched`.

The byte prefilter restored the originally held list and property timings in the matched original-row series. The two candidate arms reported list index at 1.45×, property access at 1.73× and 1.78×, integer arithmetic at 0.13×, float at 0.16×, and nested loops at 0.15× and 0.16×. All 25 eval samples per engine per arm matched. The native Go race selection passed. Managed Barn reported `73 passed, 2 deselected` with capability admission, and pinned Toast reported `71 passed, 2 skipped, 2 deselected` in the same selection. The two skips are declared checkpoint/no-load target cases. Raw combined timings are in `.tmp/b8-prefilter`.

## PR draft

Run complete scalar range additions between existing tick checkpoints

Recognize the existing range-add bytecode and run successful integer and finite-float iterations in a compact loop. Preserve each iteration's three checked ticks and return to normal dispatch before the clock checkpoint, tick limit, or an unsupported value. The original integer, float, and nested-loop rows are below 1.2× Toast. Keep #278 open for list indexing and property access.
