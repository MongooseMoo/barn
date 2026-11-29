# Barn #1346 review repair

## Goal

Keep coarse preflight off the commit gate for denied calls and prevent a live mutation when a provisional preflight loses validation under the gate.

## State

The task runtime aborts a failed validation when it can retry. Standalone hooks keep the failed transaction and return normally from the boundary callback. The coarse boundary returns the validation error before any staged flush or live mutation.

Rejected preflights must carry the facts that produced their errors if a task catches an error and continues. Missing objects and nonnegative missing verb indices now record their respective dependencies.

The two focused builtin regressions reported `PASS`. Pinned Elle on seed 412 returned `true` for both healthy models, with one committed observation for each new held definition path. The `valid-reads` and `verb-scans` controls returned `false` with witnesses naming `definition-object-absent` and `definition-verb-index-missing`. Raw evidence is in `/tmp/barn-pr1346-elle-YwZvyY` in WSL Debian. `git diff --check` exited zero.

## Decisions and why

Keep the retry path unchanged. Check the transaction's existing validation result at the shared coarse boundary, immediately after the callback and before staged topology can flush.

Keep absence in the scalar read set and reuse the verb-list scan for missing indices. Use the existing validity and verb-scan negative controls for the two held observations.

## Surprises

Authorization preflight itself now introduces the read that can fail renewal. A standalone hook previously reached the fresh permission lookup when it carried no unrelated stale read.

## Next step

The current-default previews with #1326 and #1332 each exited zero at the reviewed PR heads. Retain the recreate mutation flag and parent checks from #1326 and the transaction-aware renumber call and player-membership tracker from #1332. Verify the full pinned workflow on the PR and queue tree.
