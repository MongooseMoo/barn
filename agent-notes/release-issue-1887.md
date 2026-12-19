Plan: "yup, your ordering. take care of the stuff you can/should take care of, subagents for the rest"

- [x] Prove the new Go tests fail on unchanged origin/master: `go test ./builtins ./server -run 'HoldInput|ForceInput' -count=1` in a scratch worktree of origin/master with the test files copied in. Done when each new test fails there | Evidence: scratch worktree of origin/master 9b7b687e with the three test files: TestBlockingReadUnderHoldInputReturnsHeldLine and ...TakesNextLine fail with E_INVARG, TestForceInputUnderHoldInputIsReadUnquotedAndNeverFlushes fails (read = 0, want "quoted"), TestForcedFlushCommandIsNotAFlush fails (forced line flushed inside ForceInput, never queued)
- [x] Make forced lines skip the worker flush check (InputEvent.Forced). Done when `go test ./server -run TestForcedFlushCommandIsNotAFlush -count=1` passes and failed before | Evidence: before the worker change it failed with [">> No pending input to flush..."]; after, ok
- [x] Run gofmt/vet/tests for changed packages: `go test ./builtins ./server ./command -count=1`. Done when all pass | Evidence: gofmt -l empty, go vet and staticcheck on builtins/server/command clean, go test ./builtins ./server ./command ok
- [x] Run suite rows on fixed Barn: `make conformance-k` with the suite worktree. Done when admission + 4 rows pass | Evidence: WSL make conformance-k with suite worktree: 5 passed, 8 deselected; also read.yaml, http.yaml, flush_input.yaml, connection_lifecycle_toast_oracle.yaml: 82 passed
- [x] Commit named paths: `git commit` on release/issue-1887. Done when the commit exists | Evidence: commit "Serve read() under hold-input and keep forced lines out of the flush command" on release/issue-1887, rebased onto origin/master 9b7b687e; go test ./builtins ./server ./command ok after the rebase

# Release issue 1887

## Goal
Fix MongooseMoo/barn#1887 for v1.0.0: blocking read() under hold-input, ForceInput quoting/flush on held input.

## State
Fixed and committed on release/issue-1887 (not pushed).
- Before the fix the issue reproduced in code on origin/master (dcc15779):
  - builtins/connection.go:79-82 rejects blocking read() with E_INVARG when hold-input is on.
  - server/input_processor.go:775-789 holds a line before trying a suspended read() reader.
  - server/input_processor.go:861-862 ForceInput holds the raw line (no #$" unquote) and runs the flush-command check.
- Toast source (origin/master):
  - tasks.cc:1362-1378 make_reading_task: E_INVARG only when no queue, already reading, or out of input; hold_input irrelevant.
  - tasks.cc:1120-1122 enqueue_input_task wakes the queue when tq->reading even with hold_input.
  - tasks.cc:1675-1677 run_ready_tasks dequeues DQ_FIRST while reading, so held lines go to the reader.
  - tasks.cc:583-593 dequeue_input_task strips the #$" quote prefix (TASK_QUOTED) unless disable-oob.
  - tasks.cc:2886-2903 bf_force_input calls enqueue_input_task directly: a forced line is never a flush command (flush check is only in new_input_task, tasks.cc:1170-1180).
  - execute.cc:3619-3655 bf_read has no hold-input check.

## Findings
- (resumed agent, 2026-12-18) Uncommitted earlier work in the worktree: builtinRead no longer rejects hold-input and takes a held line first (builtins/connection.go); Session.HoldInput split out of HandleHeldInput, never flushes, leaves a line for a waiting read() reader (builtins/network.go); worker re-holds a line whose reader vanished, ForceInput holds the unquoted line via HoldInput (server/input_processor.go). Tests: builtins/read_hold_input_test.go, server/force_input_hold_test.go.
- Suite worktree C:/Users/Q/barn-work/suite-barn-issue-1887 branch release/barn-issue-1887 already has commit "Pin read() behaviour under hold-input and force_input quoting" (4 rows in builtins/read.yaml; Toast 5 passed, pre-fix Barn 4 failed, fixed Barn 5 passed per its note).
- Remaining defect on the same path: a forced line that is not held (hold-input off, or a read() reader waiting) is enqueued and server/input_processor.go:775 runs HandleHeldInput on it, whose flush check (builtins/network.go:1111-1124) flushes on an explicitly set flush-command. Toast bf_force_input (tasks.cc:2886-2903) calls enqueue_input_task directly; only new_input_task (tasks.cc:1170-1180) checks flush. So a forced ".flush" to a waiting reader is flushed in Barn instead of read.
- Fixed: command/input.go adds InputEvent.Forced; server/input_processor.go ForceInput sets it, and the worker uses Session.HoldInput (no flush check) for a forced line instead of HandleHeldInput. Test server/force_input_hold_test.go TestForcedFlushCommandIsNotAFlush.

## Decisions and why
- Forced lines are marked on the event rather than moving all flush matching to the transport: the transport flush (server/input_processor.go flushConnectionInput) skips binary, OOB and quoted lines, and the worker check still covers explicitly set flush commands for those; changing ingress was outside this issue.

## Surprises
- A network line "#$\".flush" with an explicitly set flush-command ".flush" is unquoted at the worker and then flushes in Barn (HandleHeldInput matches the unquoted line). Toast compares the raw line in new_input_task (tasks.cc:1175), so it would not flush. Not fixed here; candidate follow-up issue.
- Toast's new_input_task flush-checks binary-mode and OOB lines too (server.cc:1571 passes every received line); Barn's ingress flush excludes them. Not verified on the oracle; candidate follow-up.

## Next step
Push and open the PR when ordered; the suite branch release/barn-issue-1887 (C:/Users/Q/barn-work/suite-barn-issue-1887) should merge first and .github/conformance-suite.sha move to it if CI is to run the new rows.

## PR draft
**Serve read() under hold-input and keep force_input lines out of the flush command**

Blocking `read()` no longer fails with E_INVARG when hold-input is set: it returns a line already held, or suspends and takes the next line, as Toast's make_reading_task and run_ready_tasks do. A line that arrives while a read() task waits goes to that task instead of being held. `force_input()` lines are held without the in-band `#$"` quote prefix and never run the connection's flush command, whether held or queued (Toast's bf_force_input enqueues without the flush check).

Checked: new Go tests in builtins/read_hold_input_test.go and server/force_input_hold_test.go fail on master and pass; go test ./builtins ./server ./command, go vet and staticcheck pass. Managed conformance with MongooseMoo/moo-conformance-tests release/barn-issue-1887: the four new read.yaml rows pass on stock WSL Toast and on this branch (they fail on master); read.yaml, http.yaml, flush_input.yaml and connection_lifecycle_toast_oracle.yaml: 82 passed on this branch.

Fixes #1887
