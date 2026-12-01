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

## Next step

Publish the independent PR, save its hosted isolation artifacts, and track exact-head checks and the queue result.
