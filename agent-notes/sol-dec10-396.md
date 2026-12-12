<!-- codex-stop: 01a2627b-688e-7ed1-932b-637e861e4800 -->
- [x] Replay the completion harness on the historical baseline at both levels three times | Evidence: historical-cohorts.jsonl and 12 cohort rows in the experiment record all six process exits and raw denominators.
- [x] Attribute one-player say time per slice and measure the identical Toast workload | Evidence: 94 Barn task histories and quiet Toast run.json, 18/18 completed and incomplete 0 at WSL load 7.95 to 6.56.
- [x] Record verified thresholds and evidence | Evidence: workload diagnostics and the completion-gate experiment reference completed post-fix floors 48/s and 51/s.

## Goal

Resolve the historical real-workload baseline and completion-gate thresholds in #396.

## State

Independent worktree created from origin/master. The separate #265 archive does not satisfy this fixture-specific comparison.

## Decisions and why

Use historical disposable trees and preserve attempted, completed and unsettled counts.

## Surprises

The exact 106,067,660-byte checkpoint survives in Debian WSL under `/tmp/barn401-profile.2WlK5p/source.db`. Its checksum and the October 2 sound catalog match the prior experiment; the checkpoint was copied to the worktree's private evidence directory. The archived historical patch's unchecked insertion hunks landed outside both functions on application. The compile errors at `task_factory.go:510` and `task_runtime.go:1071` identified it. The disposable baseline now uses the byte-identical issue-head harness and manually anchors the two intended completion signals immediately after each output flush. Both historical test executables build.

## Next step

The six historical runs alternate the two revisions on Windows, with the original mix, fixed fixture/catalog and settings, and a separate log per cohort. Preserve unsuccessful windows. Follow with the current one-player native diagnostic and qualify a schedule-preserving Toast login on the exact archive.

Pinned Toast's `server.cc` handles emergency `continue` by entering the listener startup path in the same process. It does not checkpoint or reload on that path. This supports an isolated one-player TCP oracle from the exact archive after creating a temporary account in memory. Each historical process records its starting and ending CPU load. The first two runs both exited 1; the earlier build recorded 1 and 16 unsettled at 1 and 16 players, respectively. Keep these failure denominators and queued task frames.

The first four process logs returned exit 1 and preserved all 16-player denominators: earlier run 1 finished 22/38, reference run 1 finished 32/39, reference run 2 finished 69/79, and earlier run 2 finished 25/38. Native frames show queued `say` continuations in `#2585:length` and the SQLite `:execute` path. The current Barn diagnostic and isolated Toast control are queued sequentially after the historical cohorts.

All six historical invocations finished with exit 1. Earlier run 3 acknowledged 22/38 and reference run 3 acknowledged 44/54 at 16 players. The current Barn diagnostic then returned `submitted=63 completed=63 failed=0 unsettled_at_return=0` and `PASS`. The 94 retained root-task histories each have four VM attempts and three accepted continuation generations. The first Toast attempt stopped before launch because the temporary runner's expected checksum string contained an extra character. The verified archive checksum corrected it and the next run reported player #2, production mode, the original checkpoint checksum and an open repaired SQL handle. The isolated listener is settling.

The first measured Toast attempt acknowledged two commands in 9.737 s and preserved the two sample IDs. The observer did not shut down with its completeness footer. Its tail repeatedly reported suspension of the acknowledgement fork while the zero-delay poll was active. The retry uses a 5 ms polling delay for that fork, waits for the native barriers outside the measurement window, and stops the owned producer while draining the observer.

The retry exited zero and returned `input_unchanged=true committed=2 aborted=0 unknown_outcomes=0 transport_failed=0`, elapsed 12.102 s and p50/p99 6511.55 ms. WSL one-minute load sampled during measurement was 42.17 on 16 CPUs. A separate 30-second control is waiting for the goodput runner's existing load limit of 8. The earlier loaded result and partial capture remain available separately.

After restart the 30-second control had completed with `committed=7 aborted=0 unknown_outcomes=0 transport_failed=0 incomplete 0`. Its one-minute load rose from 7.80 to 16.51, so retain it as a loaded control. No previous owned children were active. The next quiet attempt stopped before measurement with `WSL load did not fall below 8.0` at 10.80. The #1458 and #1436/#2075 workers held new heavy runs while load was falling. The 60-second submission attempt now allows a longer wait for the same cutoff.

The final 60-second control finished `acknowledged=18 committed=18 aborted=0 unknown_outcomes=0 transport_failed=0 input_unchanged=true` in 60.487 s. One-minute WSL load was 7.95 at submission start and 6.56 at drain. The raw replay returned `18 0 incomplete 0 60.487047270988114 3356.96 3622.48`. Neither owned process remained afterward. Both waiting workers received release.

## PR draft

**Title** Record the historical Mongoose completion gate and pinned Toast say reference

**Body** Replay the issue-head completion harness on the pre-change runtime and the reference build with the original checkpoint and catalog. Record each attempt and its unsettled commands. Attribute current one-player say time from native per-task records and measure the same command on pinned Toast from the original checkpoint. Document the validated post-fix completion floors of 48 commands/s at one player and 51 at 16, with terminal-completion requirements. Closes #396.
