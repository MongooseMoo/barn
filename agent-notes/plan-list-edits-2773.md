<!-- codex-stop: 01a2d447-a9f9-7012-a676-2ee101f1d96f -->
- [ ] Publish the list edit change in a Barn pull request against master.
- [ ] Follow the PR checks and the merge queue through completion.
- [ ] Verify the two-parent merge on master and closure of #2773.
- [x] Reproduce the reported managed workload and fail the 128-element structural regression on baseline. | Evidence: before1.log and toast1.log in .tmp/2773. TestIndexedListSingleInteger failed at length 128 with "integer edit copied the dense list".
- [x] Implement immutable list edit transitions, lazy sizes and the owned batch copy. | Evidence: TestIndexedListSingleInteger, TestIndexedListIntegerTransitions and TestRegisterIndexedListBatch passed.
- [x] Exercise branches, equality, quotas, concurrency, consumers and checkpoint restoration. | Evidence: Focused tests in types, vm and builtins passed. Saved aliases matched across nine managed sessions with admission. Final race measurements below.
- [x] Compare the crossover and the original task and record evidence in the implementation commit. | Evidence: Final managed series, paired Go controls, race checks and retained heap measurements below.
- [x] Trace the edits and the consumers that determine their cost and correctness. | Evidence: Compiler, VM, builtin, store and serialization paths below, including the independent batch limit.
- [x] Compare designs and record the recommendation, edge cases and evidence. | Evidence: Transition table, ownership and size invariants, version-switch and path-copy alternatives below.
- [x] Specify implementation order, regression coverage and crossover measurements. | Evidence: Four ordered steps, exact issue loop and measurement matrix below.

# Barn #2773 · Make one changed position cheap

## Goal

A 128-element list should survive repeated writes to one integer with no copy of its backing array, no map, and no chain of past versions. A saved version must still read exactly as it did when saved. Make the common case a consequence of the representation.

## State

Implemented locally. [#2773](https://github.com/MongooseMoo/barn/issues/2773) reported 1,693 vs 154 µs and 664 vs 137 µs for 200 assignments. The final managed medians here were 704 µs before, 64 µs after and 96 µs on stock ToastStunt. These are wizard task elapsed times. Local raw vectors, XML and admission evidence are under `.tmp/2773`. The first oracle attempt passed but the observer watched the wrapper and missed the output. Subsequent runs recorded results at the inner test call.

## Surprises that change the design

1. **Discarding the result can change what gets measured.** Keep the outer assignment in `v=l[1]=i`. The compiler preserves the result with a duplicate and store after the index operation (`compiler/lower_assignments.go:74–88,379–385,417–425`). The register loop requires a final index store followed immediately by POP (`vm/derived.go:153–160`). A bare `l[1]=i` can use one private slice per batch below 256 (`vm/derived.go:587–604,638–651,665–681`). Its 256 controls batching. Leave it independent of the threshold for persistent edits.
2. **The first assignment in the report changes nothing.** Slot 1 starts at 1. The raw-value check already returns the input in that case. The list persists across all seven samples. On 64-bit builds the other 199 writes in sample one copy 199 × 128 × 24 = 611,328 bytes of element payload alone (`types/value.go:39–53`, `types/list.go:196–208,602–621`). This is arithmetic from source, not an allocation profile.
3. **Both public paths end at Value.Set.** See `vm/vm.go:2233–2234`, `vm/op_index.go:112–137`, `vm/collection_helpers.go:18–32` and `builtins/lists.go:109–131`. The builtin narrows its index to signed 32 bits and is memoized (`builtins/lists.go:962`). A miss can compare old arguments via Identical and retain versions subject to a byte budget (`builtins/memo.go:104–114,138–198`). Vary the RHS. Measure both rebinding the result and repeatedly editing the same source. A memo hit says little about Set.
4. **The current two paths do opposite things.** At length 8+, an integer can be overwritten by a string using a single slot over the same base. An integer over an integer copies until 256, then pays for a map even for one key. Calling the current integer helper on a single slot forces contiguous storage (`types/list_indexed.go:83–128`, `types/value.go:422–427`). Merely using the slot helper for all small edits copies on every change of position.
5. **One stored difference and the last write can be different positions.** Change A, change B, restore A. B remains in the slot, A is the cheap mismatch against the previous version. The current single-slot constructor leaves `edited` zero. Store writes and memo comparisons use `Identical` (`db/store/store_txn_properties.go:667`, `types/value.go:291–314`). Keep its fallback for unrelated lists that happen to agree at the last edit.

## Decisions and why

Use one immutable dense base plus **zero, one or several differences**. Keep the existing two payload types. No parent links, mutable ownership inference, new VM instruction or second map implementation. A register batch owns its temporary slice. A published list does not own its aliases.

[Baker, pp. 2–3](https://static.aminer.org/pdf/PDF/000/327/921/incorporating_mutable_arrays_into_logic_programming.pdf) shows where the work goes when a mutable current array switches versions. Barn has simultaneous readers, including old versions. Keep their read cost independent of history. [Clojure’s persistent vector](https://github.com/clojure/clojure/blob/master/src/jvm/clojure/lang/PersistentVector.java#L165-L194) copies a path for updates. Barn already has a persistent map for distributed edits and a dense base for contiguous consumers. Introducing a vector tree across those consumers would solve a larger problem than this issue establishes.

### A single transition rule in types

Keep `Value.Set` responsible for bounds, tiny lists, exact no-ops and finalization eligibility. Keep the existing under-eight treatment initially, including `ListEdits.Set` for nested property writes (`types/list.go:640–699`, `vm/property_assignment.go:334,415`). Use one private update path in `types/list_indexed.go`. Construct the indexed Value in one place, with a fresh empty materialization cache, original length in `n` and last write in `edited`. A nonzero `slot` identifies a single arbitrary Value, even if that Value itself is a map. Slot zero identifies an integer edit map.

| Starting state and operation | Result |
|---|---|
| Exact same Value at the position | Return the input. Leave all caller quota checks intact. |
| Dense, replacing an integer | One slot pointing straight at the dense base. The old integer holds no reference. |
| Dense, replacing a non-integer | Keep the existing private copy that clears the displaced value to integer zero. Return that dense copy if writing integer zero, otherwise store the incoming slot. Never hide an obsolete row behind an overlay. |
| One slot, same position | Compare to the physical base at that position. If restored, return the base. Otherwise replace only the header, including across type changes. |
| One slot, another position, both differences integer over integer | Where map sharing wins, build the two entries together with `NewMap` over the **same base**. No call to `sliceList()`, no intermediate one-key map. Where copying wins, apply both changes to one owned copy and return dense. |
| Several integer differences, integer over integer | Update the persistent map. Delete a key when restoring its base value. Normalize cardinality zero to the base and one to the surviving slot. Keep the just-written index as the witness on every new indexed result. |
| Moving a slot with a boxed replacement, replacing a non-integer, or leaving the map for a non-integer | Apply prior edits to one fresh slice. In this private copy always clear the target to integer zero, even if it previously held an integer. This keeps a single rebasing path and lets a zero write return the copy directly. Publish the new base with the incoming slot otherwise. |
| Input or replacement may hold a WAIF or anonymous object | Keep the finalizer-aware dense semantics. For a clean indexed input receiving such a value, apply its edits and the replacement to one owned copy, without publishing an intermediate cache. |

Here “integer over integer” checks actual tags, including the prior slot's replacement and its backing integer. A cleared zero is a real value. Never resurrect the displaced object. A boxed logical value must survive a write elsewhere. For example, after replacing A with a string and changing B to 7, folding A into the fresh base preserves it. After replacing a row at A with 0 the sanitized base already represents that result. Raw Value equality is suitable for the existing no-op check. MOO equality can equate a Boolean and an integer or strings differing in case (`types/value.go:228–253`).

### Keep the hot path small

- Make the slot's byte cost a **delta** from the base integer in the existing size field. For integer edits and edit maps it is zero. Compute logical bytes as base bytes plus delta when requested. This avoids forcing `base.byteSizeOf()` on an otherwise cold integer write (`types/list.go:173–185,343–365`, `types/list_indexed.go:76–81,102`). Finalizability can still require an initial scan. Promise constant work for repeated clean same-slot updates after that proof, not for every cold constructor.
- Small maps copy up to 16 entries. At 17 distinct keys incremental insertion builds an index. Deleting back to one need not restore flat storage (`types/map.go:35,769–805,1748–1771`). Use `visitStoredMapPairs` (`types/map_finalization.go:84–115`) for the survivor and for overlay application in `copyElements`. This replaces the separate flat and indexed walks and their temporary pointer slice. Stop after the first entry only when count is one. Never ask for sorted pairs. Do not repeatedly convert between map and dense on changes to an existing map.
- Keep `contiguous()` as the atomic publication point. Separate reading a shared slice from requesting a writable copy. Reuse the existing clone-and-apply logic for fallback and rebasing. If already materialized, clone that slice. Never edit a published slice, reuse its equality proofs for a changed value, or use the append watermark to authorize overwrites (`types/list.go:108–119,229–239,309–329`).
- There is one concrete second consumer for an owned copy. At entry to a derived batch, `append(..., base.Elements()...)` can first materialize the newly indexed result of an ordinary iteration and immediately copy it again. Use one list copy operation shared with the types code at `vm/derived.go:603`. Clone dense storage or apply edits directly into the private destination. Leave the batch guard, accounting, freeze and fallback unchanged. Check the ordinary-to-batch transition explicitly.

## Implementation and verification order

### 1. Capture the reported case unchanged

Use the [managed workflow](../docs/mongoose-conformance.md) with Test.db, capability admission in the same session and fresh processes. Check uncertain semantics against the documented WSL stock Toast oracle first. Record revisions, environment, admission, output and failures. Preserve the issue's seven raw samples per session. The setup, outer assignment, clock placement and repeated use of the same list matter.

```moo
l={};for x in [1..128] l={@l,x}; endfor
r={};
for j in [1..7]
  t=ftime(1);
  for i in [1..200] v=l[1]=i; endfor
  r={@r, toint((ftime(1)-t)*1000000.0)};
endfor
return toliteral({typeof(v),r});
```

The probe only reports the type and timings. Add a separate untimed semantic twin that retains original and intermediate aliases, checks the returned integer, both ends, length and every intervening value. Never use elapsed time as the correctness assertion.

### 2. Write the failing structural tests, then implement the transition table

- In `types/list_indexed_test.go`, use a literal length of 128 independent of thresholds. Starting from 1..128, assert exact no-op, first change, repeated overwrite, restore, and divergent branches. Require the same dense base, one direct value, no map and nil materialization for each changed same-slot result before asking for Elements. Check the original afterwards. Repeat at the last index to expose a missed comparison shortcut. Exercise cold NewList and warm append-built inputs.
- Use an independent dense model with a fresh copied slice and direct assignment for each version. Generate deterministic branching histories. Include invalid indexes, zero, negative and extreme integers, mixed tags, nested rows, a map as the single replacement, strings differing only in case, signed zeros, NaN, WAIF and anonymous references. Vary whether the parent was materialized. Compare all Get results and logical sizes against the model before materializing, then compare Elements and every saved branch. Check the displaced reference is absent from the sanitized base and a later replacement cannot retain the previous header.
- Exercise 1 → 2 → 16 → 17 → 32 → 1 → 0 differences, including restoration out of order, overwrites and repeated 1 ↔ 2 transitions. Verify no ordered map root. Keep the old 256 and 2,048 cases independent of any renamed cutoff. Run concurrent readers, materializers, branch writers and appends under the race detector. Assert stable published contents, allowing concurrent losers of the cache CAS to allocate.
- Extend `types/identical_test.go` with A/B/restore-A and independent edits sharing a witness. Assert the actual witness and absence of materialization before any equality operation that requests Elements. Exercise both comparison directions, plus NaN under ordinary and strict equality (`builtins/types.go:380–395`).

### 3. Check the VM, builtin and downstream costs

- Extend `vm/indexed_list_updates_test.go` at 128 alongside 256. Check alias branches across suspend/checkpoint/reload, nested assignment, iteration, arithmetic on reads, slice, append, concat, reverse, scatter and serialization. Persist logical contents only. The database writer reads with Get (`db/format/writer.go:368–374`), while the VM persistence walk can call Elements (`db/format/writer_vm.go:312–313`). Restored aliases need equal contents and independent edits regardless of storage identity.
- In `vm/derived_test.go`, use the existing canonical comparison and register-loop harness. Verify actual batch admission or decline for both source forms, an indexed input at batch entry, and a failing iteration after successful ones. Compare results, error, ticks, visible loop state and preserved prefix. Check the private clone cannot modify the input and does not populate its contiguous cache.
- In `builtins/lists_test.go` and the VM cases, cover exact byte limit, one byte over, a reduced pending limit on a no-op, argument-list vs result limits, and the builtin's wrapped indexes. Isolate result checks from argument construction. Preserve the task-aware WAIF path (`builtins/limits.go:449–466`, `spec/builtins/lists.md:108–110,196–212`). Include nested property writeback via ListEdits. A short mixed control is the queued-task row updated at `task/task.go:1978,2093–2105`.
- Compare an indexed read with a forced contiguous read. Get, Len, ByteSize and Identical can stay on the overlay. Elements, Equal, slicing, appending and concatenating request dense storage (`types/list.go:703–705,771–772,793–804,890–906`, `types/value.go:253`). A one-element slice after every write can negate the win. Measure this explicitly before expanding scope to other consumers.

### 4. Decide the crossover with data

Compare unchanged master, a lower map threshold alone as an experimental control, and the single-slot design. On second distinct integer edits compare direct promotion with folding both writes into one copy. Keep a single length cutoff for that decision only if a stable crossover appears. Start with the existing 256 as the conservative multi-edit baseline. Keep 128 on the direct-slot path for one difference regardless of the map decision. If a full sweep improves at a different point than alternating two positions, report both curves and favor the simpler policy that preserves the existing large-list gains. Never tune the batch threshold from this experiment.

| Layer | Workloads and evidence |
|---|---|
| Go values | Extend BenchmarkRepeatedListWrite. Sweep 2, 7, 8, 10, 16, 32, 64, 96, 127, 128, 129, 192, 255, 256, 257, 512 and 2,048. Separate one changed slot, two alternating, many scattered, sequential sweep, restores, alias fan-out and boxed rows. Vary values so writes really change. Separate first edit, steady state and materialization once vs per write. Report ns/op, B/op, allocs/op and retained memory with saved versions. |
| Compiled MOO and store | Extend BenchmarkIndexedAndAppendedSourceLists with both loop forms and listset. Keep the existing build, read, write and materialize controls. Use BenchmarkLocalPropertyEdit (`db/store/commitalloc_bench_test.go:88–124`) for its 50-position rotation and add a repeated last-position case. Check first and last index, time and allocation separately. |
| Managed task | Interleave fresh baseline, candidate and stock oracle sessions under matched settings. Record all seven-sample vectors, session medians, pooled medians, absolute differences and ratios. Separate the original probe from the added controls. Explain slower runs and retain failed cohorts. Use allocation profiles to locate any displaced copies. |

Accept when the structural invariant holds, the reported workload improves reproducibly with lower allocation, and the control cases show no unexplained regression. Inspect uncertainty around the crossover with repeated paired runs. No preselected speedup or claim of parity. Keep workload timing separate from diagnostic runs.

## Crossover and implementation decisions

Direct Go medians, ns per edit, three 35 ms repetitions on one logical CPU. The experimental lower-only build changed 256 to 8 on the original implementation. The two single-slot prototypes differed only in whether a second position chose a map at 8 or 256.

| Work | Baseline | Lower only | Slot then fold below 256 | Slot then map from 8 |
|---|---:|---:|---:|---:|
| One position, 128 | 1033 | 321.9 | 116 | 116.6 |
| Alternate, 32 | 446.5 | 320.5 | 257.7 | 580 |
| Alternate, 64 | 752.6 | 371.2 | 343.4 | 317.1 |
| Alternate, 128 | 1087 | 315.1 | 594.9 | 350.4 |
| Sweep, 64 | 712.8 | 1024 | 350.6 | 835.1 |
| Sweep, 128 | 1059 | 934.2 | 604.8 | 1010 |
| Sweep, 192 | 1451 | 872.5 | 900.7 | 949.7 |
| Sweep, 255 | 1838 | 946.8 | 998.8 | 950.6 |

Keep 256 solely for the second distinct integer edit. Alternating two positions favors a map earlier. Sequential updates pay to grow and maintain the map. Their crossover is near the existing threshold on this machine. The gap at 255 is small and these measurements do not justify another cutoff. Leave the VM batch threshold alone.

## First implementation measurements

Debian WSL, Go 1.27.4, stock Test.db. Each cell contains µs for 200 iterations per sample. Each session used the managed command and a fresh server. Execution order was Toast, baseline, candidate, baseline, candidate, Toast, candidate, Toast, baseline. All nine sessions returned the same semantic result and eight passing checks each. The timing case kept the original MOO unchanged. Controls used `v=l=listset(l,i,2)`, bare `l[1]=i` with the type of `l[1]` returned, and `v=listset(l,i,2)` with the same input each time. A local Python observer recorded returned strings after MOO execution.

| Work | Engine | Session 1 | Session 2 | Session 3 | Session medians | Pooled |
|---|---|---|---|---|---|---|
| assign | before | 668, 641, 1440, 652, 745, 870, 667 | 831, 1308, 1257, 1068, 1127, 1068, 1168 | 1353, 617, 645, 639, 589, 591, 601 | 668, 1127, 617 | 745 |
| assign | after | 69, 60, 54, 65, 56, 60, 59 | 134, 106, 132, 140, 134, 112, 247 | 72, 62, 62, 56, 67, 60, 62 | 60, 134, 62 | 65 |
| assign | toast | 87, 86, 105, 87, 86, 82, 97 | 90, 88, 97, 87, 88, 85, 82 | 129, 82, 82, 83, 83, 82, 82 | 87, 88, 82 | 86 |
| listset | before | 635, 638, 657, 672, 665, 672, 584 | 983, 885, 884, 793, 806, 762, 674 | 1104, 726, 712, 718, 717, 672, 4733 | 657, 806, 718 | 717 |
| listset | after | 106, 95, 100, 80, 93, 99, 90 | 100, 1100, 73, 102, 93, 96, 96 | 3069, 127, 89, 83, 81, 88, 81 | 95, 96, 88 | 95 |
| listset | toast | 211, 194, 179, 185, 190, 186, 207 | 183, 228, 174, 176, 192, 238, 177 | 214, 227, 214, 199, 246, 211, 205 | 190, 183, 214 | 199 |
| batch | before | 20, 29, 28, 16, 21, 16, 21 | 21, 36, 24, 18, 27, 16, 26 | 19, 32, 28, 16, 24, 16, 24 | 21, 24, 24 | 21 |
| batch | after | 21, 20, 38, 10, 12, 13, 18 | 23, 22, 20, 14, 17, 14, 20 | 19, 17, 35, 12, 14, 13, 18 | 18, 20, 17 | 18 |
| batch | toast | 85, 86, 86, 85, 91, 85, 87 | 86, 86, 84, 81, 89, 83, 95 | 80, 79, 78, 76, 78, 85, 78 | 86, 86, 78 | 85 |
| same_source | before | 1059, 643, 679, 937, 3806, 2795, 203 | 717, 1334, 892, 969, 5752, 1833, 186 | 626, 587, 814, 2384, 15800, 462, 179 | 937, 969, 626 | 892 |
| same_source | after | 64, 68, 53, 48, 60, 50, 50 | 121, 75, 114, 84, 142, 65, 106 | 81, 57, 55, 118, 51, 58, 48 | 53, 106, 57 | 64 |
| same_source | toast | 196, 184, 181, 186, 181, 187, 201 | 221, 180, 176, 179, 178, 178, 179 | 223, 188, 179, 184, 180, 193, 181 | 186, 179, 184 | 181 |

The original loop fell by 680 µs (11.46×). The second candidate session took 134 µs vs 88 µs on Toast and 1,127 µs on baseline. Concurrent local work during this series is a confounder. Its effect on individual samples is unknown. The observations include every slow sample. The measurements do not establish general engine performance.

The first implementation also showed slower string edits (189.6 to 264.6 ns) and forced materialization (1,122 to 1,307 ns). The revised code reads a single replacement directly on a same-position write, bypassing the lookup of a contiguous cache. It uses the existing dense set operation to materialize a single change.

## Revised implementation

Five paired Go samples with one CPU. Same-position edits at 128 fell from 1,255 to 123.4 ns, 3,248 to 64 B/op and two allocations to one. Replacing strings measured 157.2 vs 155.8 ns. The 1,000-row boxed control measured 268.9 vs 274.8 ns with unchanged allocation. Demanding Elements after every edit still needs the full array plus a header, 1,263 vs 1,347 ns and 3,248 vs 3,312 B/op. This is a 6.7% time cost for that pattern. No attempt is made to predict the next read.

Focused race runs passed in types (1.291 s), vm (4.319 s) and builtins (1.121 s), including canonical VM comparisons, quota, cache publication, branch history and checkpoint tests.

For 10,000 simultaneously live versions of a 128-integer list with a different first element, median retained heap growth was 32,476,064 bytes before vs 639,344 after. Three one-CPU samples per build, preallocated handle slice, GC and ReadMemStats before and after, KeepAlive after the second measurement. This local diagnostic used Go test overlays in `.tmp/2773`. A separate alloc_space profile over 100,000 updates attributed 299.41 MB flat to sliceList.set before and 5,632.34 kB to indexedListValue after. The profiles are samples, separate from the paired benchmarks.

### Final managed series

Session order was before/direct/Toast, direct/Toast/before, Toast/before/direct. Here direct is the revised implementation. All nine XML reports have eight passes each, zero failures, errors or skips, and separate admission artifacts. The untimed result was `[200, 128, 1, 100, 200, 100, 128, 128, 128, 999]` throughout. These are the focused checks, not the entire packaged suite.

| Work | Engine | Session 4 | Session 5 | Session 6 | Session medians | Pooled |
|---|---|---|---|---|---|---|
| assign | before | 801, 1812, 1298, 1095, 1639, 659, 640 | 1489, 873, 826, 620, 704, 18409, 709 | 642, 644, 686, 626, 629, 624, 618 | 1095, 826, 629 | 704 |
| assign | direct | 78, 64, 62, 59, 53, 59, 53 | 79, 84, 67, 60, 64, 66, 51 | 81, 79, 64, 57, 52, 75, 69 | 59, 66, 69 | 64 |
| assign | toast | 96, 90, 94, 98, 96, 98, 97 | 84, 107, 116, 292, 155, 83, 83 | 91, 89, 106, 93, 96, 99, 91 | 96, 107, 93 | 96 |
| listset | before | 887, 794, 835, 702, 718, 1095, 1299 | 752, 868, 832, 811, 741, 713, 699 | 997, 748, 760, 728, 775, 922, 686 | 835, 752, 760 | 775 |
| listset | direct | 136, 115, 119, 74, 137, 145, 68 | 96, 75, 68, 69, 64, 71, 74 | 94, 68, 70, 96, 76, 70, 69 | 119, 71, 70 | 74 |
| listset | toast | 201, 229, 231, 238, 230, 305, 207 | 171, 223, 199, 210, 199, 213, 224 | 189, 192, 186, 186, 222, 187, 185 | 230, 210, 187 | 207 |
| batch | before | 32, 48, 33, 354, 28, 15, 31 | 20, 25, 20, 15, 20, 15, 21 | 20, 28, 21, 16, 21, 16, 29 | 32, 20, 21 | 21 |
| batch | direct | 19, 23, 40, 15, 18, 10, 19 | 21, 23, 47, 13, 17, 22, 20 | 57, 34, 43, 32, 42, 34, 42 | 19, 21, 42 | 23 |
| batch | toast | 86, 88, 92, 98, 95, 117, 89 | 105, 82, 82, 82, 82, 82, 83 | 85, 85, 85, 85, 85, 85, 85 | 92, 82, 85 | 85 |
| same_source | before | 2169, 1391, 1189, 7021, 4676, 6957, 245 | 675, 670, 1291, 2852, 3501, 7882, 328 | 1012, 663, 605, 662, 4175, 334, 421 | 2169, 1291, 662 | 1189 |
| same_source | direct | 64, 52, 47, 62, 52, 47, 57 | 82, 51, 52, 44, 55, 45, 55 | 78, 51, 44, 50, 62, 69, 69 | 52, 52, 62 | 52 |
| same_source | toast | 195, 185, 185, 193, 213, 208, 210 | 191, 206, 178, 180, 179, 181, 181 | 200, 205, 186, 187, 188, 203, 188 | 195, 181, 188 | 188 |

The original workload saved 640 µs per 200 writes (11×). All three revised medians beat both comparators. Rebinding listset saved 701 µs (10.47×). The bare batch went from 21 to 23 µs pooled. Its last session rose to 42 µs, while the separate compiled batch control below showed unchanged allocations and similar time. The exact cause of individual slow samples, including the 18,409 µs baseline, is unknown. The first round overlapped verification activity.

### Paired Go controls

Three samples each, one CPU, order before/after then after/before then before/after. The first five rows measure Value.Set directly, the next group runs compiled programs including construction, and the last four exercise local property writes. Bytes are from the median-time sample. Compare within each row. Ratio is baseline time divided by revised time.

| Control | Before ns/op | Revised ns/op | Before B/op | Revised B/op | Ratio |
|---|---:|---:|---:|---:|---:|
| alternate/128 | 3081 | 693.7 | 3248 | 1655 | 4.44 |
| sweep/128 | 2052 | 823.6 | 3248 | 1656 | 2.49 |
| scatter/128 | 3515 | 650.4 | 3248 | 1656 | 5.40 |
| restore/128 | 2926 | 83.02 | 3248 | 32 | 35.24 |
| branch/128 | 1363 | 107.6 | 3248 | 64 | 12.67 |
| assign128 | 547516 | 122603 | 667848 | 34232 | 4.47 |
| batch128 | 48699 | 47270 | 24568 | 24568 | 1.03 |
| listset128 | 621570 | 100759 | 672568 | 35704 | 6.17 |
| append256 | 33611 | 32998 | 24792 | 24792 | 1.02 |
| append2048 | 179850 | 155894 | 120048 | 120048 | 1.15 |
| build256_no_sets | 71071 | 66402 | 24456 | 24456 | 1.07 |
| build2048_no_sets | 486910 | 435769 | 119712 | 119712 | 1.12 |
| build256_and_set256 | 569793 | 448503 | 225080 | 224168 | 1.27 |
| build2048_and_set2048 | 4907895 | 4043491 | 1967683 | 1954115 | 1.21 |
| set2048_read_and_materialize | 5310346 | 4654536 | 2084692 | 2056979 | 1.14 |
| set_pair10000 | 522626 | 476583 | 23792 | 23792 | 1.10 |
| list/500 | 1782 | 1789 | 673 | 684 | 1.00 |
| last/500 | 636.3 | 346.5 | 144 | 64 | 1.84 |
| list/4000 | 1502 | 1752 | 677 | 712 | 0.86 |
| last/4000 | 624.6 | 356.8 | 144 | 64 | 1.75 |

The 4,000-element rotation looked slower in the short run. Nine further pairs of 200,000 operations in alternating order gave 1,855 vs 1,720 ns/op. Individual times ranged from 1,591 to 2,558 before and 1,647 to 2,002 after. The sign changed, so there is no stable speed claim for that control.

## Next step

Publish the measured implementation, follow checks on its head and the merge group, then confirm master contains the tested head and #2773 is closed.
