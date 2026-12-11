<!-- codex-stop: 01a2626f-104e-7011-9041-8076ffea49f4 -->
- [x] Verify prior checkpoint concurrency evidence and current acceptance requirements | Evidence: historical fixture SHA-256 and harness matched, #1656 hosted healthy/fault and stage checks reported `SUCCESS`.
- [x] Run matched ordinary and held checkpoint experiments and retain outcomes | Evidence: eight corrected Linux arms exited 0, including both running/held controls, and all 24 observations passed reload and reader-release checks.
- [x] Resolve verified gaps in the matched fixture and verify evidence | Evidence: the production disk-size callback eliminated the harness-only exceptions and all six paired observations met the measured budgets.

## Goal

Measure checkpoint phases and concurrent committed Mongoose progress.

## State

Slice A (#478) released admission before filesystem publication. The
historical #479 comparisons used a real Mongoose graph with synthetic
ordinary and coarse writers and reported 0 versus 5,217–6,078 enclosed
writes. Those cohorts excluded gameplay, fixture task execution and sound.
The historical branch's integration did not land on master. #1656 later
landed owned capture, off-barrier materialization, held-walk and checker
evidence. #2041 now reduces materialization work through ordered inherited
name sharing. The open #2075 changes write publication, which may affect
the comparison, so use master for current evidence.

The exact 196,847,159-byte historical fixture is present locally. Both old
writer harness files match the documented hash. Empiricist's Debian WSL
is reserved for #425. The other available machine is Macmini (Darwin
arm64, 8 CPUs), and the task will look for existing fixture copies and run
both revisions on the same host if it qualifies.

Macmini's private copy matches input SHA-256
`885a55c4bc28151760f648977b090cc73c8b7cff9ac4228f4b38355dc5e3d1c7`.
The failed first launch had
`time: ./baseline.test: Permission denied` and status 126. The saved
Mach-O binaries needed execute mode after transfer. All eight rerun arms
exited 0 and produced three checkpoints each. Current Darwin logs still
report actual `checkpoint_finished` exceptions at `#1850:checkpoint_finished`
line 10, `$core.checkpoint_handler.new_proc_size = memory_usage()[1]`.
Darwin uses `resource_stats_unsupported.go` which returns the unreadable
memory error without `/proc`; the server logs the exception independently
of checkpoint publication success. Preserve these arms as exploratory.

Macmini's existing `barn-ci-arm` guest was running Linux aarch64 with
3 CPUs, 3,133 MiB available (3,425 MiB total), load 0.00, and no runner
worker. Its system disk is 100% full, so disposable inputs, outputs and
binaries use a private tmpfs directory. Keep host families separate in the
report and record Linux process memory, load and runner worker counts.

The first Linux launch failed before Go with `/usr/bin/time: No such file
or directory` (exit 127). The fresh run uses Python's `wait4` for process
peak RSS. The original benchmark host configured only the checkpoint
request callback. Its current Linux arm completed checkpoint writes, but
the inherited Mongoose completion hook raised `E_QUOTA` at line 11,
`db_disk_size()`. The production builtin returns this error if its host
size callback is absent. The historical server only called local checkpoint
hooks, so it never reached this inherited hook. Supply the real
`Server.databaseDiskSize` callback in the common measurement fixture and
retain the incomplete-hook runs as exploratory. This is a harness gap,
not a callback missing from the production server.

Use the historical comparison budgets for the corrected matched fixture:
at least ten successful enclosed writes per current running checkpoint,
maximum writer delay at most half its baseline, live post-GC heap at most
120% and peak process RSS at most 150%. Require zero hook/writer failures,
capture ownership released, and restored values inside the observed
committed prefix. The separately instrumented current running versus held
control measures production checkpoint phase boundaries. Its timing does
not enter the uninstrumented budget comparison.

The corrected ordinary pair exited 0. Its three baseline checkpoints took
6,156/4,900/5,068 ms, versus 1,360/1,977/1,874 ms with the landed writer.
Collect every raw writer and hook outcome before evaluating budget. The
local focused held-stage server race tests returned `ok` (3.298 s).
#1656's prior hosted healthy and fault shards, stage controls and
Toast-read checkpoint job appear as `SUCCESS`; this measurement worktree
does not change the pinned checker or production code.

## Result and PR draft

**Record landed Mongoose checkpoint and writer overlap**

On the historical Mongoose fixture, the current checkpoint implementation
allowed 98–1,121 wholly enclosed ordinary/coarse writes per checkpoint.
The old writer completed zero inside those checkpoints. Separately measured
current capture barriers were 0.41–7.71 ms, and ordinary and coarse writers
completed during materialization, encoding and publication. Held controls
completed zero writes inside those phases. All 24 corrected checkpoints
reloaded a value inside the observed committed prefix, with no logged hook
exceptions and no remaining readers.

Use `Refs #269`. The controlled fixture has no verified sound catalog and
uses admitted synthetic MOO writers. The evidence does not cover real
player socket latency on a matched live-world/catalog cohort. Historical
and landed portable outputs have different bytes across revisions. Current
running and held modes share the same quiescent portable bytes. The report
is in `experiments/2026-12-11-mongoose-checkpoint-concurrency.md`, and raw
comparisons and failed cohorts are under `.tmp/269`.

## Player acceptance follow-up

Use the already verified #265/#396 October 13 fixture and catalog and the
established gameplay harness. Coordinate Mac mini and WSL availability before
starting timed workloads. Verify socket outcomes and checkpoint/reload
observations on matched controls.

#265's observed run supplies the native outcome decoder, terminal probe,
roster, and the exact October 13 T0505 source with the October 11 T0348
sound backup. Both local source files match its documented hashes. #396
used a different archive and its quiet Toast result is host qualification
evidence, not a performance control for this fixture. The #425 and #427
Empiricist controllers still wait behind active CI workers. The Mac Linux
guest is released and has no free root disk, so one owned arm at a time
will use pre-staged disposable inputs and capture checkpoints on tmpfs.

The Mac pilot verified fixture and catalog, restored all 54 schedule rows,
and logged in the #2 TCP player. Its available guest memory fell to 30,912
KiB, and it completed one foreground `say` in 13,063.87 ms. One checkpoint
completed in 18,136 ms and reloaded both properties as 30. The 12-second
window missed the replacement checkpoint and is ineligible for comparative
latency. Keep the raw log, memory/load samples, exceptions, and initial
partial-catalog refusal under `.tmp/269/players`.

The approved Empiricist queue is active in command session 73768 with raw
admission receipts at `/root/.local/state/barn/issue-269-quiet.OUK6CxOA`.
It requires two accepted #425 arms and six accepted #427 arms, both
controllers exited, WSL load below 8, zero CI workers, and Windows processor
mean at most 20% at both boundaries. The receipt at 01:03:30 reported
`load=6.64 workers=4 completed425=0 completed427=0 active425=1 active427=1`.
The prepared Windows arms alternate running and held admission with the
same binary, fixture, catalog, command mix, phase instrumentation and
native outcome decoder. No measurement can start before those receipts.

Remaining **player acceptance**: read the queued cohort's status, verify
socket outcomes and latencies by phase, committed probe and reload bounds,
and retain any loaded or failed samples. Keep #269 open until the eligible
comparison is complete. The independent #266 source audit lives under
`.tmp/269/266-audit.md`.
