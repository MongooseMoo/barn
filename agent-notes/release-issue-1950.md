Plan: "fix MongooseMoo/barn issue #1950 (server: binary-mode socket input is hijacked by #$# OOB dispatch and #$\" unquoting instead of TASK_BINARY) before Barn's v1.0.0 release"

- [x] Decide from origin/master code and Toast source what is broken `rg -n "unquoteInBandInput|IsOutOfBand" server`, Done when each broken site has a file:line | Evidence: see State and Toast source below
- [x] Toast-green conformance test in the suite worktree `make conformance-toast K=binary_mode_input_keeps_out_of_band_and_quote_prefixes`, Done when 2 passed | Evidence: "2 passed, 14934 deselected" (suite branch release/barn-issue-1950)
- [x] Barn-red on unfixed origin/master `make conformance-k BIN=/root/rel1950-bin-base K=...`, Done when the new test fails | Evidence: "expected value '[cmd:#$#hello]', but got '[oob:#$#hello]'"
- [x] Failing Go tests first `go test ./server -run 'TestBinaryInputKeepsOutOfBandAndQuotePrefixes$|TestBinaryChunkMatchingFlushCommandFlushes$' -count=1`, Done when both fail on unfixed code | Evidence: "command received \"oob:#$#hello\"", "binary flush chunk produced \"I couldn't understand that.\""
- [x] Smallest fix, then gofmt, vet and tests of changed packages `gofmt -l ...; go vet ./server ./command; go test ./server ./command -count=1`, Done when all pass | Evidence: gofmt empty after gofmt -w command/input.go; "ok github.com/MongooseMoo/barn/server 21.305s", "ok github.com/MongooseMoo/barn/command 0.431s"
- [x] Barn-green on the managed harness `make conformance-k BIN=/root/rel1950-bin-fix K=binary_mode_input_keeps_out_of_band_and_quote_prefixes`, Done when 2 passed | Evidence: "2 passed, 14934 deselected, 1 warning in 278.84s"
- [x] Commit Barn with named paths `git -C C:/Users/Q/barn-work/rel-1950 commit`, Done when the commit exists on release/issue-1950 | Evidence: commit exists on release/issue-1950, "Treat binary-mode input as binary, not out-of-band or quoted" on release/issue-1950

# Release issue 1950: binary-mode input is TASK_BINARY

## Goal

Fix MongooseMoo/barn#1950: input read while a connection has `binary` set must
not be routed to `#0:do_out_of_band_command` (`#$#` prefix) or have its `#$"`
prefix stripped. Toast classifies it TASK_BINARY.

## State

- Bug still present on origin/master (dcc15779):
  - server/input_processor.go:360-363 enqueues the binary chunk with no binary marker.
  - server/input_processor.go:764-774 (processInput) routes any `#$#` line to OOB and unquotes `#$"`.
  - server/input_processor.go:563-571 (takePendingInput, read() of queued input) skips `#$#` and unquotes.
  - server/input_processor.go:607-611 (drainPendingInputs) unquotes.
- Earlier branches fix/binary-input-stream (#648) and fix/flake-binary-mode-raw-chunk (#1104) are
  merged and touch chunk reading/mode selection, not classification; they did not fix this.

## Toast source (origin/master)

- src/server.cc:1566-1572 server_receive_line passes h->binary to new_input_task.
- src/tasks.cc:1171-1180 new_input_task matches flush_cmd before enqueue for every input, binary included.
- src/tasks.cc:1075-1092 enqueue_input_task: `binary` -> TASK_BINARY before telnet, `#$"` and `#$#`.
- src/tasks.cc:583-593 dequeue: only TASK_OOB / TASK_QUOTED are rewritten; TASK_BINARY untouched.
- src/tasks.cc:1691-1770 run_ready_tasks: TASK_BINARY handled with TASK_INBAND (read() / do_command / do_login).
- src/tasks.cc:2900 force_input always enqueues non-binary.

## Findings

- Toast also matches the flush command against binary (and telnet OOB) input before classification
  (tasks.cc:1175, network.cc:547-549 and 562 call server_receive_line -> new_input_task). Barn skipped
  the flush match for binary chunks, OOB, `#$#` and `#$"` lines (server/input_processor.go:350).
  Go test TestBinaryChunkMatchingFlushCommandFlushes failed before the fix with
  "I couldn't understand that." instead of ">> No pending input to flush...".
- Go test TestBinaryInputKeepsOutOfBandAndQuotePrefixes failed before the fix: command got
  "oob:#$#hello" / "hello"; pending read() skipped `#$#hello` and returned "hello" for `#$"hello`;
  flush listed "hello".

## Decisions and why

- `command.InputEvent.IsBinary` set from the mode the reader used for the read (binaryMode), matching
  Toast passing h->binary at server_receive_line. force_input stays non-binary (tasks.cc:2900).
- Flush match made unconditional at ingress, as in Toast new_input_task.

## Verification record

- Fixture: moo-conformance-tests src/moo_conformance/_db/Test.db, 2035 bytes, sha256
  1a3f23ebb549e02ccf5341668425118fcdc935b977096add87bc2a8ef29d408e.
- Toast: /root/src/toaststunt/build-release/moo in WSL Debian, profile profiles/toast/stock-wsl-testdb.json.
- Barn red: origin/master 738ea8ef (3 commits past this branch's base dcc15779; none touch
  server/input_processor.go or command/input.go).

## Surprises

- The managed run spends most of its time collecting 14936 items over /mnt/c (Toast run 12:51).

## PR draft

Title: Treat binary-mode input as binary, not out-of-band or quoted

Body:
Input read while a connection has the `binary` option set is now marked `IsBinary` on its
`command.InputEvent`. Such input is never dispatched to `#0:do_out_of_band_command` for a
`#$#` prefix and never loses a `#$"` prefix: not as a command, not when delivered to a
waiting `read()`, not when taken from pending input, and not in a flush report. This is
Toast's TASK_BINARY (tasks.cc enqueue_input_task, dequeue, run_ready_tasks). The flush
command is now matched against every line before classification, binary chunks included,
as in Toast's new_input_task.

Checked: new Go tests TestBinaryInputKeepsOutOfBandAndQuotePrefixes and
TestBinaryChunkMatchingFlushCommandFlushes failed before the change and pass after;
`go test ./server ./command` and `go vet` pass. The new conformance test
server/binary_input_not_out_of_band.yaml (moo-conformance-tests branch
release/barn-issue-1950) passes on managed WSL Toast, fails on unfixed Barn
("[oob:#$#hello]"), and passes on this branch.

Fixes #1950

## Next step

All local work is committed (Barn branch release/issue-1950, suite branch release/barn-issue-1950).
Push and PR only when ordered; the conformance-suite branch lands with it.
