<!-- codex-stop: 01a2627b-688e-7ed1-932b-637e861e4800 -->
- [x] Trace remaining cost and establish matched baseline | Evidence: original flat backing and paired allocation measurements below.
- [x] Measure and verify improvement including holdouts and conformance | Evidence: matched Go and differential benchmarks, managed verdicts and race checks.
- [x] Prepare local commit and draft | Evidence: this tracked note contains the draft.
- [x] Compare the four original differential rows and the million-write workload with the historical revision | Evidence: both same-host tables below and complete raw receipts.
- [x] Verify whether ordinary interior writes can avoid the copy under the existing ownership and list representation | Evidence: ownership audit, measured flat result size, explicit gates, and checkpoint alias regression.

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

## Historical comparison and interior ownership

The benchmark program named BenchmarkVM/list_range_set_1M is byte-for-byte the same in the issue revision and this candidate. Both executables and tests were built on the same Debian WSL Ryzen 9 5950X host using Go 1.27.1. Linux git cannot interpret the Windows gitdir link of the detached reference worktree directly. Verified both revisions with git.exe and disabled Go VCS stamping symmetrically for the benchmark builds.

OP_GET_VAR copies a Value header into the VM stack, and OP_SET_VAR and OP_SET_LOCAL release the previous local and store the new header. A slot's next overwrite therefore says nothing about aliases held in another local, a list, a map, a database property, a frame or a checkpoint. The append frontier authorizes only previously uninitialized positions. A late runtime size error on the fast pair path also requires retaining the original list for the normal instruction path.

TestListRangeTailPreservesCheckpointAliases exercises a resumed list with two successful appends from the same prefix and an alias to the original. It passed alongside the existing quota, tick/checkpoint operand and restart tests (`ok github.com/MongooseMoo/barn/vm 0.730s`).

The original benchmark harness gives the entire million-write task a one-second allowance. Native controls completed one round (historical 947.31/1,239.55 ms at 1/16 Go processors, candidate 385.35/349.92 ms), then the next historical sample returned E_MAXREC. To avoid bias toward successful historical samples close to the limit, repeat both revisions with an identical extended task allowance in temporary test overlays. The operation count, timed region, interpreter, tick budget and production source remain identical to their respective revisions.

### Same-host acceptance results

Alternating five complete samples at each Go processor setting, with the task allowance extended from 1 to 30 seconds on both revisions. Byte and allocation counts are medians:

| VM benchmark | Original ms, min / median / max | Candidate ms, min / median / max | Speedup | Allocations before → after | Bytes before → after |
| --- | --- | --- | ---: | ---: | ---: |
| One Go processor | 788.08 / 854.03 / 935.60 | 278.89 / 289.99 / 328.37 | 2.95x | 9,000,028 → 1,002,956 | 392,017,832 → 128,283,200 |
| 16 Go processors | 691.49 / 737.86 / 749.66 | 235.99 / 262.29 / 301.42 | 2.81x | 9,000,087 → 1,002,995 | 392,034,760 → 128,301,352 |

The exact original differential rows each completed five repetitions per engine, with matching values in all 20 comparisons on each revision. Durations are milliseconds, expressed as medians:

| Original workload | Historical Barn | Historical Toast | Ratio | Candidate Barn | Candidate Toast | Ratio |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Medium slice, 200k | 264.36 | 53.22 | 4.97x | 21.62 | 54.69 | 0.40x |
| Medium interior assignment, 100k | 641.44 | 125.25 | 5.12x | 137.57 | 129.20 | 1.06x |
| Large interior assignment, 20k | 446.98 | 105.31 | 4.24x | 132.09 | 110.29 | 1.20x |
| Two-element literal, 500k | 134.75 | 54.48 | 2.47x | 68.70 | 57.73 | 1.19x |

The million-write allocation and greater-than-2.5x wall-time goals pass in both configurations. The four differential workloads are near or faster than Toast in this run. The reported large interior operation has dropped from about 12 allocations per write and 59.4 KB reported originally to two allocations and 24,624 B in direct native measurements. Its allocation-count goal passes. Its approximate 16 KB per result goal remains. A retained 1,000-element flat result must own 1,000 24-byte Values before any header, padding or allocator rounding, and the measured allocation is consistent with that lower bound.

### Bounded choices for the remaining bytes

Keep the flat layout and target only an explicitly private scalar builder. Its backing must first be proven fresh and unescaped by the compiler/VM, with mutation going through that owner only after quota and tick checks. Any copy into another value, a callback, a frame snapshot or checkpoint, or an exported Elements borrow would have to end that ownership. The current Value and VM opcode interfaces do not carry such a proof. This option can improve a proven local loop without changing read APIs, and aliased cases would still allocate a flat copy.

To reduce allocations for aliased producers too, prototype immutable chunks for large lists. A same-length narrow write could copy the changed chunks and their index while keeping other chunks shared. Elements currently exposes one contiguous backing slice to consumers. A prototype would have to avoid eagerly flattening the new representation for indexing, VM iteration, equality and finalization, and materialize a normal sequence for checkpoint serialization. Explicit alias coverage would have to distinguish retained from dropped WAIF/anonymous roots. Read/index/iteration, nested finalization, and native checkpoint holdouts would determine whether the gain justifies the representation change. The current task includes no representation change.

Raw historical and candidate outputs are in .tmp/1295-historical-million-extended.txt and .tmp/1295-exact-four-{historical,range}. Temporary benchmark overlays changed only the test allowance.
