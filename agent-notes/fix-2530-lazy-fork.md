<!-- codex-stop: 01a2a6de-2953-7460-a20b-0bfa0eae9b39 -->
- [x] Reproduce the eager allocation and benchmark delayed forks. | Evidence: TestDelayedForksWaitWithoutVM reported VM installed=true while unstarted=true. Ten 300-timer baseline samples allocated about 6.59 MB per batch.
- [x] Defer fork VM construction and verify queue, persistence and execution behavior. | Evidence: TestDelayedForksWaitWithoutVM, TestWaitingForkEnvironment, TestWaitingForkRoots and TestReadPredictionForkAndResume passed.
- [ ] Push and open the Barn PR for issue #2530.
- [ ] Verify CI, merge and confirm issue closure.

# Goal
Resolve Barn #2530 by keeping waiting forks compact.

# State
Registration now defers the live fork VM. First dispatch uses the existing
retry constructor. Scheduler eligibility includes live bodies.
The engine benchmark ran 15 batches of 300 delayed forks per sample, ten
samples per version on Windows amd64. Benchstat reported 27.74 to 13.98
microseconds per fork and 6.281 to 2.087 MiB allocated per batch.

# Decisions and why
Measure the Go engine separately from live server latency.
Preserve descriptor validation and source-restored frames. Queued listings
and persistence already read ForkInfo directly.

# Surprises
Three GC scans in engine/runtime.go used the waiting VM for references.
They now visit captured values until execution transfers ownership to the VM.
The first managed Toast run missed a timer deadline and had a teardown timeout.
Debian then reported an aborted filesystem journal. The full fork selection
is running with temporary storage on tmpfs.

# Next step
Publish the branch and follow the PR through CI and the merge queue.
