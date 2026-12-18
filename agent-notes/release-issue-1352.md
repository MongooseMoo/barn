Plan: Q's order via team lead: "fix MongooseMoo/barn issue #1352 ("kill() cannot interrupt an inline curl() request") before Barn's v1.0.0 release"; if nothing of the bug remains, "add a regression test if none covers it and record the evidence in the note".

- [x] Read issue 1352 and PR 2099 with `gh issue view 1352 --repo MongooseMoo/barn --json title,state,body,comments` and `gh pr diff 2099 --repo MongooseMoo/barn`; Done when the claimed defect and prior work are known | Evidence: issue says inline curl holds the exclusive gate so kill_task publication waits; PR 2099 merged only the direct Go kill fix and a note
- [x] Read Toast's inline path with `git -C C:/Users/Q/src/toaststunt show origin/master:src/background.cc`; Done when Toast's behaviour is known | Evidence: background_thread runs the callback synchronously on the main thread when thread mode is off
- [x] Probe master with `go test ./engine -run TestMooKillInterruptsInlineCurl -count=1`; Done when it shows whether kill_task interrupts the request | Evidence: on master kill_task returns 0 while pending, request cancelled, victim killed, v=5
- [x] Prove the test guards the fix with `go test ./engine -run TestMooKillInterruptsInlineCurl -count=1` in a worktree of the parent of the split-I/O commit; Done when it fails there | Evidence: both subtests fail there with "kill_task() did not finish while the inline request was pending"; pass at the split-I/O commit
- [x] Verify with `go test ./engine -run 'TestMooKillInterruptsInlineCurl|TestDirectKillStopsInlineCurlContinuation' -count=5 -race` and `go vet ./engine`; Done when both pass | Evidence: ok github.com/MongooseMoo/barn/engine 4.877s; vet clean; gofmt -l empty
- [x] Commit test and note with `git commit` on release/issue-1352; Done when the commit exists | Evidence: this commit

# Release issue 1352: kill() cannot interrupt an inline curl() request

## Goal

Fix MongooseMoo/barn#1352 before v1.0.0: a MOO `kill_task()` must interrupt a pending inline (`set_thread_mode(0)`) `curl()`.

## State

Done. The behaviour the issue describes is already gone from master for ordinary task slices. This branch adds the regression test that pins it: `engine/curl_kill_test.go` `TestMooKillInterruptsInlineCurl` (direct `curl()` and `call_function("curl", ...)`).

## Findings

- The issue (and PR #2099's note `agent-notes/sol-dec10-1352.md`) described the inline request holding the exclusive commit gate, so task-row-only and mixed `kill_task()` publication waited for the HTTP request to finish.
- Master no longer does this. `builtins/store_reads.go:46-54` routes `curl` (and the other external I/O builtins) to `ExternalIO.BeginExternalIO` when the VM has an `ExternalIO` and can suspend. `engine/split_io.go:21-41` commits the slice prefix (`CommitPrefix`, line 33) and releases the gate (`slice.gate.release(tx)`, line 37) before the request runs. `engine/split_io.go:12-16` installs `ExternalIO` on every task-slice VM that can retry; root task VMs are resumable (`engine/task_runtime.go:399,464`).
- Proof by test: `TestMooKillInterruptsInlineCurl` fails on the parent of the commit "Commit I/O prefixes and retry from the returned value without holding the exclusive gate" (both subtests: "kill_task() did not finish while the inline request was pending", 5 s timeout) and passes at that commit and on current master. On master, `kill_task()` returns 0 while the request is pending, the loopback server observes request cancellation, the victim ends `TaskKilled`, its committed prefix `#0.v = 5` stays and its `finally` suffix (`#0.v = 99`) never runs.
- Toast (`git show origin/master:src/background.cc`, `background_thread`): with thread mode off the callback runs synchronously on the single main thread, so in Toast no other task, and no `kill_task()`, runs until an inline `curl()` returns. Toast cannot interrupt an inline request at all; the issue asks Barn for more than Toast does, which Barn's concurrent runtime can give without a MOO-visible ordering Toast forbids (the outcome is the one Toast gives for a threaded `curl()` killed while waiting). No conformance test added: Toast has no behaviour here to pin.
- Remaining fallback (not changed): VMs without `ExternalIO` still cross the boundary through `BeforeIrreversibleEffect`, which holds the exclusive gate across the request. These are server-initiated hook VMs built in `engine/call_verb.go:472-475` (no slice, so `bindVM` never runs), playback tasks, and the 64th retry attempt (`engine/split_io.go:14`). Whether a MOO `kill_task()` can target such a hook execution was not verified.

## Decisions and why

- No Barn source change: current master already passes the failing scenario; per the brief, add a regression test and record evidence.

## Surprises

- PR #2099's note predicted a grant handoff was needed; the later split-I/O change removed the gate hold instead.

## Tests run

- `go vet ./engine`: clean. `gofmt -l engine/curl_kill_test.go`: no output.
- `go test ./engine -run 'TestMooKillInterruptsInlineCurl|TestDirectKillStopsInlineCurlContinuation' -count=5 -race`: `ok github.com/MongooseMoo/barn/engine 4.877s`.

## Next step

None for the ordinary task path. If hook-VM curl interruption is wanted, it needs split I/O for `callVerbWithArgstr` VMs.

## PR draft

**Pin MOO kill_task() interruption of an inline curl()**

Adds `TestMooKillInterruptsInlineCurl`: a wizard task commits `#0.v = 5`, starts an inline `curl()` (directly and through `call_function`) against a loopback server that holds the request, and a second task calls `kill_task()` on it. The kill returns 0 while the request is pending, the server sees the request cancelled, the victim ends killed with the prefix kept and its `finally` suffix not run. The split I/O boundary already releases the commit gate before external I/O; this test fails on the commit before that change and passes on master. Checked with `go test ./engine -run 'TestMooKillInterruptsInlineCurl|TestDirectKillStopsInlineCurlContinuation' -count=5 -race` and `go vet ./engine`.

Fixes #1352
