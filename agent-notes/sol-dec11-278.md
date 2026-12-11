<!-- codex-stop: 01a2627b-688e-7ed1-932b-637e861e4800 -->
- [x] Identify and measure the original B8 rows on matched Barn and pinned Toast. | Evidence: every arm parsed 25/25 results per engine with all paired values equal.
- [x] Verify any optimization through tick, VM holdout, and checkpoint coverage. | Evidence: 73 managed Barn passes, focused VM race suite, and all 22 holdouts in all four arms.
- [x] Record each row against the 1.2× threshold and draft the delivery. | Evidence: four rows pass and property access remains above the threshold.

## Goal

Resolve the remaining B8 tight-loop costs while preserving observable VM behavior.

The baseline parsed 50/50 probes for each engine with equal values. On the original rows its Barn/Toast ratios were 1.40× list index, 1.69× property access, 2.08× integer arithmetic, 1.86× float arithmetic and 2.08× nested loops. The compiler already emits a fused range check and cursor advance. The first experiment batches the existing scalar addition loop sequence, with the original three checked ticks per body iteration and fallback before any budget or preemption boundary.

The first candidate reached 0.13× integer arithmetic, 0.16× float arithmetic, and 0.16× nested loops. It regressed the unrelated list and property rows. A negative-pattern memo still left the list row slower, so the next variant probes just the two possible addition positions before calling the recognizer. The original matched holdout's baseline `map_index_set_1M` failed with E_MAXREC under the fixture's one-second budget. Rerun all holdouts with an identical larger benchmark-only budget on both arms. The failed cohort remains in `.tmp/b8-matched`.

The byte prefilter restored the originally held list and property timings in the matched original-row series. The two candidate arms reported list index at 1.45×, property access at 1.73× and 1.78×, integer arithmetic at 0.13×, float at 0.16×, and nested loops at 0.15× and 0.16×. All 25 eval samples per engine per arm matched. The native Go race selection passed. Managed Barn reported `73 passed, 2 deselected` with capability admission, and pinned Toast reported `71 passed, 2 skipped, 2 deselected` in the same selection. Its two declared skips require index extensions and anonymous objects. Raw combined timings are in `.tmp/b8-prefilter`.

All four corrected BenchmarkVM arms finished. Their largest observed relative slowdowns were the two small string/list rows (13.2% and 12.0%) and defined property access (7.3%). The exact original list and property benchmark medians moved 2.2% and 1.5% respectively. The raw holdouts are in `.tmp/b8-holdouts-fixed`.

The detached modulo/index/assignment superinstruction reduced the original list row to 1.203× and 1.271× in its two arms. It did not consistently reach the gate. Keep those results under `.tmp/b8-list-compare`. A separate bounded range-index experiment only skips intermediate assignments after proving the immutable list has no finalizable values and the full modulo domain is in bounds.

The scalar-range commit is open as #2131. The corrected four-arm holdout comparison completed all rows with the same 30-second benchmark fixture budget and no MOO exceptions. The first range-index matcher missed the original wide integer literal, leaving the list ratio at 1.46–1.47×. After matching the production literal encoding, that row reached 0.09× in both candidate arms with equal results. Keep the rejected series under `.tmp/b8-range-list-compare` and the passing series under `.tmp/b8-range-list-wide-compare`.

The exact snapshot property eval profile sampled 6.20 CPU seconds. Builtin calls accounted for 1.99 seconds inclusive, property access for 1.79, and the duplicated object-existence lookup for 0.54. The snapshot-only name experiment removes that duplicate lookup for an already-authorized valid read, then keeps normal protected and invalid handling. Combined candidate arms reported 1.56× and 1.57× on property access, compared with 1.75× and 1.80× on the list-only variant. Those raw timings and matching returns are under `.tmp/b8-range-list-name-compare`. The name read preserves its scalar conflict on concurrent rename and still records the existing absent-object path. The pinned Toast executable SHA-256 is `61dd1799d82f75e33cb9c42fe48bd1966199ad83fda2f6298e3a7f872cc613dd`.

The final VM race suite reported `ok 4.006s`, including both batching boundary tests, dispatch parity and native checkpoint/restart fixtures. Managed Barn reported `73 passed, 2 deselected` in `.tmp/b8-final-barn.xml`. The final pinned Elle run accepted both healthy models and rejected the scalar-read, validity-read and property-read controls. Its manifest recorded 812 parallel publications, 860 exclusive gates and six hot renewals. Keep histories, manifests and witnesses under `.tmp/b8-elle`.

All 22 final BenchmarkVM rows completed across four arms. The mean arm medians for direct holdouts include list index 76.56→3.68 ms, string concat 1.17→1.53 ms, property name 132.84→152.45 ms, map index assignment 1,268.63→1,446.98 ms and list index assignment 426.16→485.18 ms. These runs measure direct VM execution and include a shared-host workload. They do not establish which changes account for the slower rows. Raw timings and allocations remain in `.tmp/b8-final-holdouts`.

## PR draft

Batch scalar range additions and bounded list reads within tick checkpoints

Recognize existing range-add and bounded scalar list-read bytecode. Complete a chunk only while none of its instructions can reach a clock checkpoint or exhaust the tick budget. Keep native bytecode and the generic edge paths. Avoid the duplicate existence lookup for valid snapshot name reads that already have wizard authority.

| Original workload | Final Barn/Toast ratios | Result against 1.2× |
| --- | --- | --- |
| Integer arithmetic | 0.15×, 0.15× | Pass |
| Float arithmetic | 0.16×, 0.16× | Pass |
| Nested loops | 0.14×, 0.14× | Pass |
| List index | 0.09×, 0.09× | Pass |
| Property access | 1.56×, 1.57× | Open |

Refs #278. Keep the issue open for property access, whose remaining profile includes the ordinary builtin admission and dispatch path.
