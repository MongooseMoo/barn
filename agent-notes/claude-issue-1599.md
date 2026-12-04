# claude/issue-1599 (PR #1600)

## Goal
Make PR #1600 ("Reject anonymous objects saved twice under one id", fixes #1599) merge with a fuzz regression input that still fails on current master.

## State
- Worktree C:/Users/Q/code/barn-wt-1600, origin/master merged in.
- Merge queue run 47252080145 failed: corpus input FuzzReadDatabase/3402b94d16c48a53 passes on the base commit. Lead's bisect: first passing commit b03fff06 (obsolete clock records read before queued tasks).

- Bug still exists on origin/master: the adapted input 93a1b47d950b3b39 fails there with `accepted database cannot construct store: construct store: add loaded anonymous object #4611686018427387904: anonymous object #4611686018427387904 already exists`, and passes on this branch. `TestReadAnonymousObjectsRejectsDuplicateIds` also fails on master (both subtests) and passes here.
- Replaced corpus input 3402b94d16c48a53 with 93a1b47d950b3b39.

## Decisions and why
- The old input had an empty line where the obsolete clocks header goes (after the one pending finalization, an empty string). Before b03fff06 `readClocks` skipped any line; it now requires `N clocks`, so master rejected the file before reaching the anonymous section. The new input is the old one with that line spelled `0 clocks`; nothing else changed. Name is the first 16 hex of its sha256.

## Surprises
- The check is `scripts/fuzz_red_green.py --base <commit>`: every fuzz input the change adds must fail on the base and pass on the head.

## Next step
Gates, commit, push, queue.
