<!-- codex-stop: 01a2a6de-2953-7460-a20b-0bfa0eae9b39 -->
- [x] Reproduce the eager allocation and benchmark delayed forks. | Evidence: TestDelayedForksWaitWithoutVM reported VM installed=true while unstarted=true. Ten 300-timer baseline samples allocated about 6.59 MB per batch.
- [x] Defer fork VM construction and verify queue, persistence and execution behavior. | Evidence: TestDelayedForksWaitWithoutVM, TestWaitingForkEnvironment, TestWaitingForkRoots and TestReadPredictionForkAndResume passed.
- [x] Push and open the Barn PR for issue #2530. | Evidence: https://github.com/MongooseMoo/barn/pull/2545 links #2530 and auto-merge is enabled.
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
Debian then reported an aborted filesystem journal. On tmpfs the managed WSL
Toast fork selection passed 64 with 20 skips. The fork directory with its
queued_tasks provider and admission passed all 26. The stock Toast profile
lacks finished_tasks. The repository now routes PR work to the cluster and
the database comparison to runners that have the fixture.

# Next step
Watch #2545 through CI and the merge queue and check #2530.
