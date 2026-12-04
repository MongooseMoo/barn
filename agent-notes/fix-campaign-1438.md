<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Verify close, buffered write, handle ownership and blocking-read paths. | Evidence: regular buffered file regression failed because close returned while the position lock remained held. The source confirms the unlocked handle ownership and identifies the actual pipe read boundary.
- [ ] Publish the repair with focused close and pipe tests.
- [ ] Pass CI, merge through the queue and verify issue closure.

# Barn issue 1438

## Goal

Flush regular buffered writes exactly once on close, retaining interruption of a blocked pipe read and normal handle/error behavior.

## State

Wave 20 boundary was verified: PRs #1576 and #1577 reached 30 successful checks with only workstation Toast remaining, and #1477 reached an evidence-only disposition.

`builtins/fileio.go:56-62` bypasses fflush after every failed TryLock, including a regular writer holding positionMu. `builtinFileClose` looks up and releases the handle in separate map lock intervals, allowing competing closers to obtain the same handle. `Session.Close` already swaps the handle map under its lock, then calls the same Go close function. `fileio_stdio.go:93` is the actual OS read boundary. Close and nonregular read need to coordinate atomically so a read cannot start after close decides it is safe to wait for the position lock.

## Decisions and verification

Detach the handle in the lookup lock interval. The stream uses one atomic transition at the nonregular OS read boundary to arbitrate whether close interrupts an active read or can wait to flush. Operations that acquired a handle before detachment but have not started stdio get the normal invalid-handle error if close has begun. Session.Close still uses the same low-level close after its existing map swap.

The regular-file test failed on the old code with "close returned while an operation held the position lock". It now confirms only one closer succeeds and checks the bytes on disk. The pipe test waits until the reader has entered the OS read path before issuing close. Both passed ten iterations on Windows.
