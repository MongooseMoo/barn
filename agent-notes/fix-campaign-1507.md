<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Confirm and fix the stdin FIFO, canceled-waiter, and bounded-line behavior. | Evidence: the first two tests failed on the previous implementation. All four authored tests passed after the fix, including slot clearing and an ordinary small-limit fixture.
- [ ] Verify green checks for the independent PR.
- [ ] Verify two-parent master merge and issue closure.

# Barn #1507 process stdin waiter handling

## Goal

Deliver input in registration order to live `read_stdin()` suspensions, release references to removed waiters, and bound the memory spent reading each line.

## State

The runtime wires its `os.Stdin` through `server/server.go:223`. `builtinReadStdin` (`builtins/system.go:919-937`) suspends and registers the real task. `ProcessStdin.readOne` (`builtins/stdin.go:42-63`) uses `ReadString` without a limit, then pops the newest waiter without clearing its slice slot. A killed or otherwise resumed task rejects the later `Resume` call, whose result is currently discarded. A stale waiter can consume a line that another task should receive.

## Decisions and why

Use the normal task suspension generation and checked resume operation. A single reader goroutine drains FIFO, clears popped entries and retains at most one line while waiting for a live receiver. Bound input at 5 MiB, following Barn's existing network input setting, while discarding overflow through its own newline so later lines stay synchronized. Return the existing literal `E_INVARG` failure for an oversized line. Test the limit with small ordinary fixture data.

## Surprises

`task.ResumeGeneration` detects both a killed task and a live task that moved on to a different suspension. A pre-read state check alone cannot guarantee that the same suspension still owns the result after I/O.

## Next step

Publish the independent PR and watch the tested head through CI.
