# Retry snapshots retained by suspended tasks

## Goal

Release obsolete retry state while a MOO task remains suspended. [Barn #1519](https://github.com/MongooseMoo/barn/issues/1519)

## State

- The Windows Mongoose heap watcher reported 1,275,747,616 live bytes at startup, 2,694,001,944 before the first observed checkpoint, and 5,219,171,112 after two checkpoints. The profiles attributed about 2.3 GiB of the growth to task slices. An isolated store checkpoint returned to 1,099.2 MB after collection.
- `runTaskSliceAdmitted` installed a callback that captured the current `taskRetryState`. The next slice copied that callback into its retry snapshot, retaining earlier activation locals and attempt state.
- `TestResuspendedTaskReleasesEarlierRetrySnapshots` fails on the original code with `live suspended task retained its first frame snapshot after two more slices`. It passes with the fix. The focused Windows continuation suite passed, and the three selected retry tests passed ten race-enabled repetitions in WSL.
- Both isolated builds completed two checkpoints under the same GC policy on identical Mongoose input. At 174 seconds, post-GC heap was 2,583,326,264 bytes on the original build and 1,326,948,272 bytes on the patched build. Sampled RSS at that point was 11,364,064 KiB and 7,433,524 KiB respectively. The pinned Elle checker recorded 35 results and zero errors.

## Decisions and why

The boundary callback captures the retryable boolean and belongs to one execution attempt. Clear it when releasing the execution context and exclude it from cloned retry contexts.

## Surprises

The live heap started growing before the first observed checkpoint. The direct checkpoint measurement and the task profile show where the retained bytes came from.

## Next step

Verify the GitHub checks on the proposed fix.
