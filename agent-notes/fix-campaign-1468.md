<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Confirm #1468 and record its disposition. | Evidence: Five bounded record-validation checks failed before the fix and passed afterward, alongside the valid definition/reference control.
- [ ] Follow any fix through checks, merge, and issue closure.

# Investigate Barn issue 1468

The checkpoint WAIF reader currently branches on the first byte, never checks a creation record's declared ID, discards its property-definition count without a sign check, and consumes the closing line without checking for a dot. Barn and pinned Toast writers emit numeric, sequential `c N` definitions, `r N` references and the `.` record terminator. The reader should enforce these framing rules, preserve early WAIF registration for circular values, and report malformed records as errors.

The first G: worktree checkout could not create its index because the original repository's metadata is on a full C: volume. Work resumed in the standalone G: clone after restoring this note byte for byte. Debian WSL returned an input/output error during a source probe, so the pinned Toast writer source was checked via its GitHub revision. The verification uses bounded parser records and the existing valid definition/reference format.

`go test ./db/format -run '^TestReadWaifRecordFraming$' -count=1` initially returned nil for each invalid record variant. It passed after checking the definition marker and index, the nonnegative property-definition count, and both record terminators. The positive control resolves a CRLF-terminated reference to the same WAIF identity.
