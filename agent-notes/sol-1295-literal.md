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

## Range and slicing follow-up

Profile the remaining range costs on the literal branch. Use the
historical candidate read-only and preserve snapshot, quota, and
continuation behavior.

The historical checkout is at the pre-fix implementation and its
living note stops at investigation. #1640 supplied exact-size flat
range copies, full replacement reuse, and incremental metadata.

Range profiling on the literal candidate confirms two distinct
remaining costs. The million-range loop sampled 57.57% of allocated
bytes in the three-value result and 42.14% in the two-value
replacement. Large range replacement puts 99.10% of allocated bytes
in the result representation. The medium read profile put 91.24%
inclusive CPU in the copied slice, including 57.23% in allocation,
25.87% in typed copy, and subsequent GC work. Contiguous 1,000-element
results have a 24,000-byte element-storage floor on amd64 before
header and allocator rounding.

Disassembly shows the measured loop builds an integer pair and
uses it once in a local range assignment whose expression value
is discarded immediately. The trial recognizes that encoded path
at fast dispatch, leaves the bytecode unchanged, checks both
quotas, and declines at either tick slow path. The shared types
constructor still copies exactly the retained spans and keeps
its metadata rules. Ordinary expression results, partial
execution, property writebacks, and errors use the normal opcodes.

Eight alternating trial samples gave a 45.23% median improvement
on the 1M range loop (730.9 to 400.3 ms, p=0.001), with broad timing
spread during concurrent CI load. Per-run allocation dropped from
2.001M to 1.003M and from 213.7 to 122.3 MiB. The three other range
timings, pair literal and integer control had no significant
movement. Large-range allocations dropped from 7,043 to 5,047
including setup. Stock managed Toast passed all 8 range checks
including admission. Exact-tree verification now covers replacement
and result quotas separately and observes the original operands
when the second charged instruction hits a checkpoint.

The setup-free large-range types benchmark confirms `24 bytes/Value`,
`24,624 B/op` and `2 allocs/op` in all five runs. The VM's original
large fixture also builds 1,000 entries each benchmark iteration,
so amortizing totals over 2,000 writes includes roughly 0.52 setup
allocations per write. The result itself reaches two allocations.
The suggested 16 KB target remains below the 24 KB flat payload
floor, even if a future implementation combines the header and
backing. The medium slice still allocates and bulk-copies a
contiguous result. Sharing the source would retain discarded
references and needs a separately designed ownership change.

Nine alternating comparisons reran the original unmodified issue
benchmark at its reviewed revision on the same Debian Go 1.27.1
amd64-v3 host. Historical, literal-only, and range-follow-up medians
were 838.9, 498.3 and 312.9 ms. The candidate reaches 2.68×
historical speed and 1.003M allocations, satisfying both 1M gates.
Candidate and stock managed Toast each passed 8 range checks.
All 63 final differential results matched. Final Barn/Toast
ratios were 1.01× medium assignment, 1.13× large assignment,
1.12× pair literals, and 3.35× medium slicing. The medium slice
parity and large byte gates remain open.

The native checkpoint test passed after a completed fused write and
with suspension in the replacement pair. The exact quota tests also
passed. Merge-tree checks were clean with current master and
#1814, #1793, #1799, #1800, and #1818. Focused VM, types and compiler
tests passed in the #1814 range projection, and its managed session
reported `13 passed` with admission and the splice-order cases.
The PR update draft is
`E:/barn-campaign-1295-literal/range-pr-update.md`.

Full independent `go test ./vm ./types ./compiler -count=1`
finished with `ok` for VM (270.027s), types (6.209s) and compiler
(1.815s). The separately added native restart regression passed
its focused run. The follow-up is committed on the same branch.

## Medium range reads

Isolate the medium-slice cost while preserving copied ownership,
retained-value lifetimes, and native bytecode behavior.

The original workload repeatedly reads the same exact bounds from
the same immutable list. The latest paired differential measured
177.50 ms Barn / 52.92 ms Toast. The slice allocation profile places
97.91% of allocated bytes in the copied element backing. Using a
view would keep unselected Go references and the whole backing alive.
List identity comparisons are structural, and copy-on-write list
operations preserve the existing visible elements. Try a per-VM
one-entry weak memo for repeated immutable slices, retaining copied
ownership and bypassing finalizable results.

Ten paired Go samples show 42.936 → 3.062 ms (−92.87%) and
60,237 → 243 allocations for repeated medium reads. Repeated
large reads fall from 115.641 → 1.572 ms. Small, changing-bound,
changing-source, and large changing-bound cases show no significant
timing or allocation regression. The first access only records a
non-owning admission hint. Matching reads resolve weak source and
result identity, and the copy is recreated if either is gone.

The actual 200,000-call differential now reports 20.53 ms Barn and
56.69 ms Toast, with all 63 values matching. Managed stock Toast
and Barn each report `5 passed` including admission, a retained
WAIF remaining usable, the unselected WAIF being finalized, and
copied aliases surviving subsequent writes. Ten repetitions of
the direct types regressions passed, including Go collection of
a discarded source and of an unused result held only by the memo.

Current master and #1814, #1793, #1799, #1798 and #1818 merged
cleanly in merge-tree checks. Draft `slice-pr-update.md` is in
the campaign directory. #1295 stays open for its 16 KB allocation
target even though the original medium read now beats the oracle.

`sliceList` is the only TYPE_LIST representation. Small inline
holders also store ordinary 24-byte Values. The 16 KB estimate
cannot describe a separately owned flat 1,000-element result on
amd64; the measured 24,624 bytes consists of that owned backing
and its header. Weak slice memoization changes only repeated
reads and does not discount the physical write result storage.

The initial checkpoint regression exhausted the 100-tick source
fixture budget while building its list, before reaching suspend.
The fixture now uses a literal list and exercises the same memo
path within the existing budget.

The corrected native checkpoint regression passed, including
restoring a warm-read task and reading after source mutation.
Focused VM, types and compiler tests passed. The final types
holdout then passed 20 repetitions, including a simulated admission
address reuse while preserving exact weak source identity.
