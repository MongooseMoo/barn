<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Remove repeated native continuation clear-state analysis while preserving offsets and label semantics. | Evidence: The same fixed native PCs, known clears, and unknown-label result pass after replacing the per-site scans.
- [x] Verify focused compatibility tests and measure representative source. | Evidence: Authored and pinned oracle-fixture tests in the authored file passed five repeats; benchmark medians below.
- [ ] Publish and verify exact-head PR CI.
- [ ] Verify native two-parent integration and issue closure.

# Barn #1467 native continuation clear-state analysis

## Goal

Reduce repeated compiler scans while preserving the clear metadata used to restore native continuations.

## State

`NativeLayout` emits native vector offsets, references and reduce operations. For each continuation, `nativeVector.finish` invokes `clearedAt`, which scans all references for block boundaries, recomputes clear positions from all reduce operations, and scans those operations again per intervening label.

The production import path uses `NativeLayout` in `compiler/native_import.go`, and native export consumes `ClearUnknown` in `compiler/native_export.go`.

Each emitter appends refs, reduce operations, and continuation PCs in raw bytecode order. Labels are created and bound separately and require sorting a copy before a forward sweep. The last eligible label is sufficient: an earlier start can only lose a slot that the full block last cleared before that label. A later store or clear determines the same state from either start.

## Decisions and why

Keep raw native offsets and end-exclusive range semantics. Verify known and ambiguous clear results on ordinary source and compare baseline/final performance using the real NativeLayout producer.

Classify cleared pushes once per block by searching the sorted reference and reduction offsets, then advance one cursor through operations and one through ordered labels. The backward switch retains its try and implicit-variable rules. The continuation ends before its PC, so operations at that PC stay out. An interior label at the clear offset can execute the clear, while a label after it can skip it. At a block boundary the preceding call owns the continuation and the subsequent operation belongs to the next block.

## Measurements

Windows amd64, Ryzen 9 5950X, one Go processor, three 400 ms repetitions. The benchmark parses source outside the timed loop and measures the real native layout computation.

| Case | Median before | Median after | Bytes/op before → after | Allocations/op before → after |
| --- | ---: | ---: | ---: | ---: |
| Small verb | 18.45 µs | 17.96 µs | 7,176 → 7,176 | 75 → 75 |
| 128 straight-line calls | 2.136 ms | 0.320 ms | 1,320,017 → 123,248 | 2,248 → 841 |
| 64 branching blocks | 623.19 µs | 474.86 µs | 168,736 → 170,912 | 1,006 → 1,008 |

## Surprises

The branching layout trades two small allocations for materially lower processing time. Small scratch buffers avoid additional heap allocations on the small verb.

## Next step

Publish the independent PR and track exact-head hosted CI and integration. The focused tests passed `ok github.com/MongooseMoo/barn/compiler 0.260s`.
