# Goodput #330 look stall

## Goal
Stop the intermittent Goodput series failures (TestMongooseRealWorkload, goodput-series.yml) on master: player #330 `look` never settles before the 10 s deadline. Find and fix the cause in Barn production code with a regression test; no deadline raise.

## State
- Started 2026-12-03. Fix committed on fix/goodput-330-look-stall; PR opened
  against master with auto-merge.

- Evidence (10 private archives, Dec 2-3): every failure is #330 `look` in
  #1902. suspend_generation 78-328 at the deadline: the look yields hundreds
  of times. 16p wall phases show vm_attempt max>10s and retry_waste max>10s in
  most failing runs. Three samples: state=queued, lease=0, due (ready time in
  the past), execution_active=false; one with admission Active=13 Queued=0.
- World code (fixture, read with barn verb-code): #1902 has 281 contents and
  #1902:_handlers() returns 286 objects. scene_lines -> visible ->
  can_be_seen_by(line 17) -> #1902:forbids("see_inside") -> #2700:_handlers
  (pass + contents) then forbids loops all 286 handlers with yin() at line 21.
  So one look is ~281 x 286 forbids iterations: inherently heavy (O(N^2)).
- Barn builtinYin (builtins/tasks.go ~574) yields 0 s at a yin() once a
  non-forked root slice has run >= yinCommitTicks (10000); each yield goes
  through RequeueYield (engine/scheduler.go:108) and admission readmission.
- Toast bf_yield_if_needed (execute.cc origin/master ~3581) suspends only when
  ticks_remaining < min_ticks (2000) or seconds left < min_seconds (2).

- Mongoose $server_options: fg_ticks 20000000, fg_seconds 10, bg_ticks
  20000000, bg_seconds 30. So on Toast the #330 look never yields at yin()
  (ticks_remaining stays far above 2000): it is one slice.
- Barn vs Toast in-process (bench_differ, fixture 626bd284..., 3 repeats):
  `for x in (#1902.contents) #1902:forbids("see_inside", {#330, x})` Toast
  408 ms, Barn 795 ms (1.95x); the can_be_seen_by loop Toast 585, Barn 1244.
- Harness, Windows idle, look-only 16p: #330 look max 1.95 s; with
  yinCommitTicks disabled 1.40 s. Every other player's look < 125 ms.
- Harness, WSL Linux, two harnesses at once (load 11-23, goodput 214-539/s,
  CI's range): each #330 look is 60-380 slices of ~10000 ticks. Added
  whole-task totals to the timeline (in_slices, vm, admission_wait, max_gap).
  At 2.0 s elapsed: in_slices 1.23-1.72 s, vm 0.80-1.51 s, admission 14-125
  ms, max single gap 10-76 ms. So no single stall: about 30% of the look's
  wall time is between slices (requeue -> scheduler scan -> dispatch ->
  admission -> lease) and 20% is in-slice non-VM work (commit, hand-off),
  repeated at every yin-commit. Under load each yield costs about as much as
  the 10000 ticks of VM work it follows. The lease=0/queued samples are the
  task caught between two of its hundreds of slices.

- Gap breakdown (temporary scheduler instrumentation, loaded pair): of
  ~0.85 s between slices per 3 s, ~0.6 s was the requeued look waiting in the
  scheduler's pending list because every dispatch slot was taken
  (`s.inFlight >= s.workers`, engine/scheduler.go heldLocked), 136-394 times
  per 3 s; when a slot freed, admission ordering put #330 (the principal with
  the most service) behind every other ready task. Yield-barrier holds: 1-16.
- Block/mutex profile under load: in-slice waits are the scheduler mutex
  (releaseTaskExecution, RequeueYield) and runtime mutex, held by Dispatch's
  catalog scans.

## Fix
- engine/scheduler.go Dispatch goroutine: when a slice ended at a commit-only
  yin() (task.State.MarkCommitYield, set in builtins/tasks.go builtinYin), the
  worker keeps its slot and lane and runs the task's next slice itself, if the
  task is queued and due, no readier holds it (catalog scan done outside the
  scheduler mutex), no fork-family slice from before the yield is running, and
  nothing holds it. Admission still arbitrates each slice. Toast's yin() does
  not suspend there at all.
- Regression test engine/yin_commit_test.go TestYinCommitKeepsItsWorker: one
  worker; a task queued during the command's second slice must not run before
  its third. Fails without the fix ("command returned 1"), passes with it
  (100 runs).
- Rejected: raising yinCommitTicks (50000/100000): 16p goodput down
  (k100000 158-224/s vs master 306-566/s in the same concurrent rounds),
  aborts 3.6-5.5% vs 2.6-3.0%, and k100000 failed #330 looks itself.
  Rejected: running the yielded slice on the same goroutine through the normal
  selection (no gain: the slot competition remained). Not the cause: OS thread
  locking for the CPU clock (no change without it), admission readmission
  (~1% of the look).
- Measured (loaded pair, timelines, 3 s): look progress 246-398 slices per
  3 s vs base 216-255 (+24% median); gaps 0.3 s vs 0.8 s.

- Failures seen while measuring (16p, loaded WSL): base failed the #330
  look in 4 of ~30 runs (quad r1, ab r1, pair r1, earlier B5); the fix
  failed none in ~25 runs.
- Goodput, 8 interleaved 16p pairs: fix mean 704/s, base 649/s, but load
  (9-27) dominates; in the two quiet pairs base was 5-16% higher. The harness
  is closed-loop (mongoose_real_bench_test.go runWindow): a faster heavy look
  lets #330 issue more heavy looks. Per-player counts (4 more interleaved
  pairs, temporary log not committed): #330 finished 13-15 looks per 30 s
  window with the fix vs 7-12 on base, and goodput was fix 763/748/875/864
  vs base 685/789/787/487 (mean 812 vs 687). Over all 12 pairs the fix
  is ahead in 7, and its mean is higher. 1p (3 sequential rounds): fix 51/59/60,
  base 54/66/56.
- Gates on the branch: go test ./..., go test -race ./engine ./db/store,
  gofmt, go vet, staticcheck, golangci-lint: all pass.

- 2026-12-04: lead dequeued #1675 (1p and quiet 16p not shown no-worse).
  Merged origin/master into the branch. First load-gated 1p pair (gate
  load<6 on 16 CPUs): master 68/s, fix 62/s. Suspect: commitYieldUnheld
  scanned every unfinished task (Unfinished() + PendingReadier each) at every
  commit yield, a cost the requeue path does not add per yield. Fix: each
  State counts the tasks whose readier is it (task.State.readied, kept by
  setReadierLocked at all three write sites); the scan runs only while that
  count is nonzero. Test task/readied_count_test.go. Restarted the gated
  pairs (10x 1p, 5x 16p, master vs branch, interleaved) on the new build.
- Results on that build: 1p 10 gated pairs fix median 68.5/s vs master
  69/s (wins 5-3, 2 ties; means 68.0 vs 68.2): no 1p cost. Quiet 16p (load
  <6) 5 pairs: master 911/960/963/929/915, fix 903/900/896/934/896, aborts
  4.1-4.4% vs 3.65-3.71%. The extra aborts are all property-memo-shape
  (lost ~1600 vs ~170): db/store/store_txn_validation.go:64 fails any commit
  that used the property memo after props.shapeChangeTS moved. Temporary
  writer counter (store_cow.go propShapeDirty, not committed): shape bumps by
  #0:server_started 108 vs 54 and #9655:arm 19 vs 2. server_started is a
  background root yin() loop whose commits flip a property slot; kept on its
  worker it committed twice as often. Fix: keep the slot only for
  t.FromCommand tasks (a player waiting, the same flag admission uses,
  engine/admission.go:25); background loops are requeued as on master.
  Tests TestYinCommitKeepsItsWorker (command) / TestYinCommitRequeuesBackgroundTask.
- Gated set on the FromCommand build: quiet 16p (load<6) 5 pairs: master
  931/921/914/915/952 (median 921), fix 920/932/902/948/940 (median 932),
  fix ahead in 2; aborts fix 3.65-3.71% vs master 3.68-3.78%; memo-shape
  losses fix 5-11 vs master 173-246. 1p, 13 valid pairs: master median 76
  (mean 74.1), fix median 74 (mean 73.4), wins fix 5 / master 6 / ties 2.
  The previous build's 10 pairs (only difference: background tasks also
  kept the slot) were 68.5 vs 69. Pairs 14-20 were lost: C: filled to 0 MB
  on 2026-12-04 (Debian ext4.vhdx 708 GB) and WSL's root filesystem returned
  I/O errors (df, du). Deleted my own obsolete test binaries in the
  scratchpad (about 850 MB).

## Decisions and why
- Only player commands keep the slot (see above); background yin() loops
  were already fair-shared by requeueing and gain nothing a player waits on.
- Keep the slot only for commit-only yields: a MOO suspend(0) or a yield that
  readied other work must still let that work run first (Toast order).
- The readier scan runs before taking the scheduler mutex: it walks every
  unfinished task, and the mutex is the one releaseTaskExecution and
  RequeueYield contend on.
- The marker is cleared at every attempt start (task_runtime.go retryAttempt),
  so a retried attempt that did not end at yin() is not taken for one.

## Surprises
- The timeline kept only 16 slices, hiding that each look is hundreds of
  slices; whole-task totals added to the header.

## Next step
2026-12-04: lead freed C: (16 GB) and restarted WSL. My harness dir
/root/gp-work had grown to 41 GB (one copied binary and work dir per run);
cleared, and runlin.sh now deletes each run's copy. Gates on 3460a041 pass:
gofmt -l ., go vet, staticcheck, golangci-lint, go test ./..., go test -race
-count=1 ./engine ./task ./db/store (twice). 1p, all 20 gated pairs on the
FromCommand build (load 0.2-5.6): master median 72 (mean 72.5), fix median
72 (mean 71.6); wins fix 7 / master 8 / ties 5; per-pair difference -0.9/s,
sd 3.2 (standard error 0.7): no regression beyond noise. Aborts fix
0.65-0.92% vs master 0.64-1.09%. Loaded (4 concurrent harnesses, load 16-24),
18 runs per build: failed #330 looks master 1, fix 0. Goodput first looked
10% lower, but slot 4 (last started) always ran highest and always held
master; with the layout swapped the fix led. Slot-balanced (12 per build):
median master 281/s, fix 285/s; #330 looks per window master 3-6, fix 5-7.
PR body updated with these numbers; requeued #1675. Watch the PR's checks to merge, then watch goodput-series.yml on master for
#330 look failures. The look itself stays ~2x slower than Toast's VM
(bench_differ forbids loop 1.95x); that VM gap is separate work.
