<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Capture and verify a real pre-change Barn frame. | Evidence: Production checkpoint writer captured the running compiler's v2 frame. The original loader and interpreter resume it to 6.
- [x] Remove unused loop-local instructions from new code while preserving exact older restore behavior. | Evidence: Both old frame forms resume to 6, another native checkpoint restores the running old frame, and changed code or fingerprints remain rejected.
- [ ] Measure the new path, publish, and verify exact-head PR CI.
- [ ] Verify native two-parent integration and issue closure.

# Barn #1466 loop result temporaries

## Goal

Lower while and collection loops without allocating a result slot that can only be zero. Preserve checkpoint resumes.

## State

Both loop lowerers initialize and read a hidden result slot; no break can assign it. Range loops already emit immediate zero. The runtime stores a Barn v2 frame whenever the Toast exporter refuses its continuation. The Barn reader recompiles source and matches its fingerprint, or in v1 matches saved bytecode and constants exactly. Loop-bytecode changes affect those checks.

## Decisions and why

Capture a pre-change Barn checkpoint written by the production writer. Keep legacy lowering only as a reconstruction candidate after the usual exact match fails. No serialized format change is planned.

The 1,049-byte `vm/testdata/legacy-loop-results-v2.db` comes from compiling and running a while with a two-element inner collection loop, yielding on its first iteration, then calling `dbformat.WriteCheckpoint` on the yielded VM. The old compile used 8 locals and 87 code bytes. The v2 format stores its fingerprint and internal local values. The focused test also forms a v1 frame from that exact old program, resumes both across the second yield, and rejects changed v1 code and a changed v2 fingerprint.

After removing only the loop stores and reads, the original checkpoint failed with `frame 0 (#0:): compiling its source no longer gives the program the task ran`. The fallback must preserve the old code and slot allocation exactly. Native export also reconstructs the program's call-site table and checks its fingerprint, so export needs the same fallback to preserve future checkpoint behavior of surviving old frames.

The regular compiler omits both hidden slots and pushes immediate zero at loop exit. The old mode bypasses the current source-key cache and runs only after the ordinary program mismatches. V2 accepts it only when it reproduces the persisted fingerprint. V1 accepts it only when it matches saved code and constants, including fork candidates. Native call-site export also retries only after fingerprint mismatch. A restored old frame's second yield exports to Toast form and resumes on the new lowering.

## Measurements

The focused old and new checkpoint tests and the paired benchmark passed five runs (`ok github.com/MongooseMoo/barn/vm 5.475s`). The fresh fixture compiles to six locals and 79 code bytes, down from eight and 87.

The paired Windows amd64 single-processor VM benchmark ran 48 while loops and 48 collection loops. Each candidate executed with the same registry, VM pool and expected result, and source compilation was outside the timed loop. Median old versus current was 47.515 versus 27.884 µs per execution, 290 versus 194 local slots, and 4,811 versus 2,791 code bytes. The new layout stays below the wide-operand threshold. Median allocations remained 241 and 8,864 B/op.

## Surprises

The first whole-fixture benchmark included constructing a VM and a separate session, and the unpaired runtime numbers did not isolate the effect. The paired benchmark uses the same executable and production VM acquisition for both layouts. Existing #1560 changes elseif lowering in the same file, and #1359 is an unfinished coverage implementation in overlapping compiler files. Neither implements this fix.

Hosted Elle run 46631607441 completed successfully on the published head. Its healthy/faults-1/faults-2 artifacts contain 13/10/12 checker results and zero errors. Seed 395 independently recorded parallel 806, exclusive 681, exclusive gate 864, hot renewal 9, verb memo 495, suspends 481, forks 14, native exceptions 48, and read-only observations 135. The archives include raw histories, manifests and anomaly witnesses at `G:/barn-sol-campaign/evidence/issue-1466/elle-1587/`.

The initial hosted unit job failed `TestExtendedOpcodeLoopEndsOnTicks` on a leading named while. Removing the loop prologue can put its condition at offset zero. `compileContinue` treated zero as unset, emitted an unpatched forward jump, and the VM attempted to read index 4294967295. Use -1 as the unresolved sentinel so an immediate zero target is emitted, consistent with the jump emitter's existing negative-target convention.

The corrected opcode test and the old/new checkpoint tests passed together five repeats (`ok github.com/MongooseMoo/barn/vm 1.147s`).

## Next step

Track exact-head checks on [PR #1587](https://github.com/MongooseMoo/barn/pull/1587), preserve its hosted isolation artifacts, and verify its queue result when runner capacity permits.
