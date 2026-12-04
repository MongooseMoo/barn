<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Trace and confirm partial buffered text behavior when switching TCP binary mode. | Evidence: pinned source and managed recordings preserve pending text literally. The bounded Barn baseline failed with first post-binary text read "next", omitting the empty line.
- [x] Verify the required transition semantics and draft a focused repair for publication. | Evidence: the pinned source expressly resets its CR flag after successful binary input. The focused pipe test passes ten times after that reset.
- [ ] Pass CI, merge through the queue and verify closure.

# Barn issue 1420

## Goal

Handle partial buffered text and subsequent binary bytes correctly when TCP binary mode changes.

## State

Wave 27 verified at 30 successful checks each with only workstation Toast queued. This branch starts at freshly fetched origin/master.

## Decisions and why

The documented stock Toast source `src/network.cc`, `pull_input`, appends only the bytes from the current socket read to the pending text stream. It clears `last_input_was_CR` after dispatch, and leaves `telnet_state` and its command stream intact. `network_set_connection_binary` only changes the mode flag. Prior managed Toast evidence in `reports/system-layering-binary-input-evidence.json` covers literal tilde, ordinary pending text, and escaping external binary bytes. Barn's existing tests preserve those results. The mode switch reported here exposes a narrower difference in `server/transport.go`, where the binary read clears `lineBuf` but leaves `lastWasCR` set.

## Surprises

The report's proposed re-encoding and telnet reset would change the pinned behavior. The installed Go `bufio.Reader.Discard` immediately succeeds for exactly the current `Buffered()` count under the transport's single-reader invariant. The managed Debian WSL oracle is presently unavailable, verified with `wsl -d Debian --exec /bin/true` returning exit 1 and `execvpe(/bin/true) failed: I/O error`. The checked-in pin's source explicitly resolves the framing behavior. PR #1572 edits the adjacent write path; compare the final changes without taking its work.

## Next step

The ordinary pipe test starts with `first\r`, dispatches a binary chunk, then sends `\nnext\n`. Baseline output reports `first text read after binary = "next", <nil>; want an empty LF-terminated line`. The scoped reset after consuming the successful binary chunk passed ten runs (`PASS`, package 0.184s). Publish for the full server and MOO conformance checks.
