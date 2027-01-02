<!-- codex-stop: 01a2d447-a9f9-7012-a676-2ee101f1d96f -->
- [x] Trace the edits and the consumers that determine their cost and correctness. | Evidence: Compiler, VM, builtin, store and serialization paths below, including the independent batch limit.
- [x] Compare designs and record the recommendation, edge cases and evidence. | Evidence: Transition table, ownership and size invariants, version-switch and path-copy alternatives below.
- [x] Specify implementation order, regression coverage and crossover measurements. | Evidence: Four ordered steps, exact issue loop and measurement matrix below.

# Barn #2773 · Make one changed position cheap

## Goal

A 128-element list should survive repeated writes to one integer with no copy of its backing array, no map, and no chain of past versions. A saved version must still read exactly as it did when saved. Make the common case a consequence of the representation.

## State

Planning only. The baseline is [#2773](https://github.com/MongooseMoo/barn/issues/2773). Its two sessions reported 1,693 vs 154 µs and 664 vs 137 µs for 200 assignments, Barn vs stock ToastStunt. Those are elapsed times in a wizard task. No new timings or profiles establish a crossover, a CPU attribution or a player-latency effect. The issue revision and the inspected remote master have no diff under `types`, `vm` or `builtins`.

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
| Moving a slot with a boxed replacement, replacing a non-integer, or leaving the map for a non-integer | Apply prior edits to one fresh slice. Keep the target integer if already safe, otherwise clear the target reference there. Publish the new base with the incoming slot. Normalize if the incoming value equals the cleared integer. |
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

## Next step

When implementation is ordered, start with the unchanged probe and the 128-element structural regression. The unresolved empirical choice is when a second distinct integer edit earns a map. No implementation or performance run is part of this plan.
