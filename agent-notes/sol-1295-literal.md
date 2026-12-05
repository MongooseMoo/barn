<!-- codex-stop: 01a24684-eba6-7292-9645-5a804dd930b5 -->
- [x] Reproduce the pair, coordinate and range workloads | Evidence: baseline and candidate differential each matched 63/63; raw runs are retained on E:.
- [x] Verify the scoped optimization and compatibility | Evidence: all VM, types, compiler tests passed. Managed Toast and candidate each passed 7 checks, and the #1814 projection passed 12.
- [x] Deliver a local scoped commit and draft | Evidence: sol/1295-literal and E:/barn-campaign-1295-literal/pr-draft.md.

# Barn #1295 list literals

Isolate the list construction cost from the range and range-set work.
Compare #1752's coordinate control and the original two-element
literal workload, retaining ordinary VM and checkpoint behavior.

#1640 is merged and already brought pairs down from five allocations
to one singleton plus one pair. A separate small-range singleton trial
was discarded after allocated bytes increased 11.04% without a
significant time gain. Current compiler emits an incremental prefix;
the native checkpoint mapper records that prefix by instruction.
#1814 changes splice evaluation in the assignment lowering path.

The third element currently grows the pair using a backing array, a
separate watermark, and a list header. The pair append also computes
the finalizable proof and then calls a constructor which derives a
second proof before the caller replaces it. Measure those concrete
costs without changing the opcode sequence.

The 50,000-coordinate Go baseline has 250,031 allocations per VM
execution, about five per literal. Initial managed setup admitted
Toast and passed the simple and suspended cases. The two fixtures
starting with assignment were submitted in expression mode and
returned that first assignment. Switched those cases to statement mode.

The corrected stock Toast fixture passed 7 checks including
admission. Baseline differential matched all 63 calls. Medians
include 102.96 ms Barn / 55.44 ms Toast for the original pair and
26.48 ms / 12.42 ms for coordinates. The first candidate combines
the triple's eight-byte frontier, backing, and header in one
allocation, leaving the singleton and pair representation intact.

The first trial lowered the 50k coordinate allocations from
250,031 to 150,031 and the five-element workload from 450,021 to
350,021, but allocated 400 KB more per loop. The sequential
benchstat run showed no significant coordinate or five-element
elapsed improvement and slower untouched controls. The differential
showed faster coordinate and simplex workloads alongside slower pairs.
Do not promote the trial without a paired holdout that resolves
the control drift and the bytes increase.

The exact-size triple variant trades the fourth-slot CAS path for an
exact three-element backing. It is being compared in alternating
samples with a four-element holdout. The separate pair candidate
reuses the resolved finalizable proof already computed by append,
instead of rechecking both operands in the two-element constructor.

In 12 alternating samples the exact-size triple improved the
coordinate VM workload by 11.38% and cut 40% of allocations. It
made four-element literals 16.18% slower with 34.01% more allocated
bytes. That rules it out as a generic append change. The pair proof
variant showed no significant difference on any of six VM workloads
and kept the same allocation count. A direct storage-only holdout
is running before deciding whether to retain that variant.

The storage-level holdout also found no significant savings for the
pair metadata shortcut. Reverted it. Next trial fuses the existing
three-instruction pair prefix only in the fast dispatch loop, when
the second value is a tick-free local or constant load. The original
bytecode and checkpoint layout stay intact and still execute on a
failed guard, quota failure, tick checkpoint, or coverage recording.

The 12-pair alternating VM run supports the dispatch change:
pair −39.25%, coordinates −19.89%, four elements −21.83% and five
elements −13.88%, each with p < 0.001. Singleton and append timings
showed no significant change. Pair allocation fell from 100,021 to
50,070 per 50,000 literals; periodic tick boundaries account for the
remaining singleton allocations. Added tests for an inclusive
quota, exact quota failure, and the actual tick checkpoint.

Managed stock Toast, stock Barn and the candidate each passed all
7 selected tests including admission. The candidate differential
matched all 63 calls. Compared with baseline, Barn median time went
102.96 → 64.19 ms for 500k pairs, 26.48 → 22.01 ms for 50k
coordinate triples, and 36.53 → 30.07 ms for the rounded simplex
control. Toast medians for those same candidate runs were 54.91,
12.08, and 17.65 ms.

The 1M range-assignment loop dropped from 580.64 to 453.57 ms,
from 304,017,520 to 224,095,680 bytes, and from 3,000,026 to
2,001,003 allocations. The latter reaches the issue's allocation
target. The historical 2.5× elapsed target, the large-range allocation
and byte targets, and several Toast parity targets remain open.
The large-range holdout still allocates about 24.8 KB and 3.52
objects per assignment when setup is amortized over 2,000 iterations.

The disposable candidate merges cleanly with #1814, #1793,
#1799, #1800, and #1818. The actual #1814 projection is in
`E:/barn-campaign-1295-literal/projection`.

The ten-pair dispatch holdout shows no significant time or allocation
change in integer arithmetic, float arithmetic, list indexing or the
`abs` builtin loop. Focused quota, VM checkpoint, aliasing and native
layout tests passed in the #1814 projection.

The full candidate command `go test ./vm ./types ./compiler -count=1`
reported `ok` for all three packages (VM 220.086s, types 5.675s,
compiler 1.165s). Managed #1814 projection additionally reports
`12 passed`, including admission. The independent change merges
cleanly with current master. The PR draft uses `Refs #1295`.
