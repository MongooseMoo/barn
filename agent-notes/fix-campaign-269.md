# Issue 269

## Goal

Verify the checkpoint capture, publication, and performance acceptance evidence for #269.

## State

Keep open. The amended issue explicitly requires the slice-B merge into default branch. Ancestry checks on the inspected master tree returned 0 for #478 and 1 for #479. GitHub lists #479 as MERGED with base `fix/269-checkpoint-publication`, and the branch's experiment/evidence and checkpoint capture module are absent from master.

Current ordinary `server.dumpCheckpoint` runs `Checkpoint.Capture` inside the runtime barrier and calls Serialize and Publish after releasing it. Terminal mode retains the barrier across all three. `Checkpoint.Capture` calls `SnapshotWithRoots`, which holds the exclusive commit gate and a store read lock throughout anonymous planning and the full numbered-object/ancestry walk. Current ordinary serialization/publication are therefore distinct from the missing nonblocking walk. The gate still protects an all-or-none snapshot; removing it independently would change correctness.

The #479 historical experiment reports detached graph capture, byte equality on a quiescent state with empty task/connection metadata, separate task/WAIF persistence tests, and six interleaved ordinary/coarse writer trials. In the historical candidate, maximum latency was 1.075–10.943 ms versus 6,284.076–7,337.762 ms baseline and 5,217–6,078 writes completed within each candidate dump. Candidate post-GC heap increased about 3.2% and peak RSS was within the 150% budget. These measurements cover admitted writer responsiveness and do not supply current gameplay tail latency, a complete elapsed admission pause, or a result from master. The experiment explicitly separates synthetic task drain and callback timing.

## Historical acceptance evidence

- The branch includes held actual server-stage coverage for object walk, serialization and publication, with ordinary and coarse writes and captured reload verification. It also includes numbered bounds/ancestry and runtime task resume, kill and collection tests, including pending-only roots, graph cycles and retained/released histories.
- Quiescent canonical byte equality is recorded for fixed metadata; shared WAIF identity/sidecar behavior has separate tests. Terminal publication and recovery tests cover interruption, directory-sync/rename faults, failed rollback, corrupt saved pair, and panic namespace. This confirms what the historical branch tested, not its current integration.
- Downloaded authentic reports and raw checker artifacts to `G:/barn-sol-campaign/evidence/issue-269`. Test XML counts 13,146 overall with 0 failures/errors and 443 skips (12 passed checkpoint-named rows, 1 skipped; both pending-finalization rows pass, as does admission). Notifications are 8 passed. The checker preflight exited 0, six healthy verdicts were true and all ten deliberate controls false. All three healthy manifest pairs have checkpoint capture/reload/overlap counts 12/12/41 append and 11/11/40 register. Raw graphs and histories are retained.
- The historical measured performance includes six constrained writer trials and the separate capture/walk/serialize/publish phase inventory. It cannot establish gameplay latency or a complete real active-world drain profile. Exact current performance budgets and evidence remain pending for the landed feature.

## Next step

Current master is still missing the independently owned capture. An isolated merge-tree preflight reported 11 content conflicts with the historical integration across format staging, store publication, admission and Elle. Porting is now authorized. Use the historical diff for the capture and coverage, preserve newer production paths, and validate a scoped independent branch.

The current equivalent of the donor's locked begin helper is the reader-floor registration in `currentReadTSAndRegisterShard`. The capture will take a single short publication gate and store lock to pair that registration with directory bounds and copied unversioned anonymous state. Current property-name scratch/positional placeholder handling stays in the shared resolver, and the newer file-stage/recovery/checker hooks stay in place. Current directory anonymous accounting has only a count. Compute its small capture index at existing slot transitions, so imported numbered-directory anonymous objects will not impose a boundary scan.

Working tree has initial store capture, historical WAIF resolution, inherited slot-name reuse and checkpoint stage integration. Ordinary materialization now happens after barrier release via the existing Serialize entry point; terminal capture still invokes Serialize and Publish inside the existing barrier. The existing abort/error stage fixture passed (`ok github.com/MongooseMoo/barn/db/format 1.757s`). Next add focused held-walk and retained-capture fixtures and integrate the current checker path.

Added a bounded actual server held-walk test for ordinary and coarse commits, and a separate checker fixture that records two committed MOO append transactions and the one real MOO observation from a normal published/reloaded checkpoint. A held walk straddles the later atomic writer; the existing history oracle should accept the historical pair and reject the test-only mixed pair. The new cases use the existing pinned workflow and shard partition.

The current race runs passed the store graph/retention and format stage tests three times (`db/store 5.391s`, `db/format 4.473s`), the actual server held-walk test three times (`server 7.619s`), and both independent checkpoint observation fixtures (`engine 4.760s` and `3.685s`). Local artifacts contain three actual committed records per history, with the healthy restored pair [1]/[2] and the test-only mixed [1]/[2,4]. Each manifest records capture, writer overlap and restored read. A fixture hang during development was a reload attempted before releasing the ordinary output-path lock; the fixture now closes the checkpoint after publish before opening its output, just as the server does. The historical graph fixture also now uses the current anonymous identity namespace.

Driver tests (9) and actionlint pass. Current pinned Elle verdict and managed checkpoint/conformance receipts remain for the PR. No new real-fixture performance result is claimed.

## Hosted correction

Jepsen stage-controls job 142890388733 failed the preflight `TestCheckpointConcurrentLoadAndPublishKeepsOneGeneration` before running isolation cases. A fixture installed the identical mutable WAIF object into two independent publication domains; resolving it at the second store's timestamp returned no image. The historical branch had a fixture correction absent from the first port. Preserve the same persisted identity using an independent payload for the initial generation. The writer still validates ownership and the original test checks are preserved.

The corrected concurrent publication/reload fixture passed ten race-enabled runs (`ok github.com/MongooseMoo/barn/db/format 54.261s`, exit 0).
