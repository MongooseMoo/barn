<!-- codex-stop: 01a2627b-688e-7ed1-932b-637e861e4800 -->
- [x] Trace remaining cost and establish matched baseline | Evidence: original flat backing and paired allocation measurements below.
- [x] Measure and verify improvement including holdouts and conformance | Evidence: matched Go and differential benchmarks, managed verdicts and race checks.
- [x] Prepare local commit and draft | Evidence: this tracked note contains the draft.

## Goal

Reduce the remaining large-list range assignment copying costs in #1295 while preserving immutable list semantics.

## State

#2080 reports five-integer literal construction dropping from 106.69 to 28.75 ms per 100,000 constructions, all 27 values matching Toast, medium and large assignments still 1.92 and 1.88 times Toast, and a 1,000-element result using 24,624 allocated bytes. Current master already allocates exact flat storage, bulk-copies three regions and computes byte size from the shorter valid set when the base size is cached. The VM generic and integer-pair fast paths use the same types/list.go owner. Its append frontier permits writing beyond all published list lengths. It cannot write through a previously published interior range. Persistent ordered maps are a separate representation and cannot supply the list's contiguous Elements contract.

## Implementation

Reuse the existing concatenation allocation and frontier for tail range insertions. The pair specialization passes its two values and known metadata directly, so it retains the temporary-list elimination. Keep the existing compact allocation for results of two or three elements. Wide replacements on a cold or tainted source resolve finalization only for retained values when more elements are removed than kept. The original flat backing is kept for alias safety. Tail growth reserves extra capacity when the frontier needs a new backing.

## Measurements

Four direct samples on one Go processor, same test binary source aside from the current and original list implementation. For 100 two-value tail insertions starting with 1,000 values:

| Path | Before | After | Before bytes/allocs | After bytes/allocs |
| --- | ---: | ---: | ---: | ---: |
| Ordinary | 520.88 µs | 15.04 µs | 2,760,384 / 200 | 45,768 / 102 |
| Integer pair | 512.40 µs | 12.95 µs | 2,760,384 / 200 | 45,768 / 102 |

Cold removals retaining eight of 1,000 and 8,192 values took 2.23 µs to 0.27 µs and 14.98 µs to 0.27 µs. The warmed controls stayed about 0.25–0.26 µs. Warm narrow interiors still allocated 24,624 bytes at 1,000 elements and 196,656 bytes at 8,192 elements. Five one-processor native samples had a 266.61 to 265.71 ms median on the original million-write workload, with 128,283,200 bytes and 1,002,956 allocations throughout. These measurements do not establish a narrow-interior improvement. Reducing those copying costs needs mutable backing authority or a segmented representation, beyond the current flat-list change.

Both managed engines reported `28 passed, 2 skipped, 2 deselected`, including canonical admission, aliasing tail insertions, wide replacements, and existing 64-bit bounds. The two skips were packaged 32-bit variants. Additional raw receipts are under .tmp/1295*.

The paired bench_differ runs each returned 15 of 15 matching values. Barn's tail insertion median went from 14.16 to 0.83 ms, and Toast's control was 11.88 and 12.50 ms in those two runs. Barn's original medium and large interior controls were 1.05x and 1.06x Toast before and 0.96x and 0.98x on the candidate. Those unpaired lane times vary and the native holdouts showed unchanged allocation counts. Existing ordinary list concatenation allocated 2,027 times in both runs, with overlapping timing ranges of 240–311 µs before and 276–330 µs after.

The types, VM, and compiler suites and focused race tests for concatenation and range replacement passed. A read-only merge-tree projection with the live #2080 head had no conflicts. The change leaves that branch independent.

## PR draft

Reuse list tail storage during range assignment

Route tail-only range insertions through the existing append frontier, with exact byte counts and no temporary list for the two-integer fast path. Resolve finalization in wide replacements by inspecting only retained values when the removed part is larger. Keep independent copies for interior writes and preserve list aliases.

One hundred inserts into a 1,000-value list fell from 2,760,384 to 45,768 allocated bytes. Managed Barn and Toast both reported 28 passing cases, and paired differential benchmarks matched all 15 results in each run. The original interior assignment retains its flat backing cost.

Refs #1295
