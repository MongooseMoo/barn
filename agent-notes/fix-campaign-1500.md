<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Determine the oracle-backed disposition for #1500. | Evidence: Managed stock Toast admission and CR probe both passed. The Barn value reader/writer regression failed before the fix and passed afterward.
- [ ] Follow any fix through checks, merge, and issue closure.

# Investigate Barn issue 1500

The canonical Debian WSL oracle uses stock Toast at `/root/src/toaststunt/build-release/moo` from source ref `03af4fa`. In `db_io.cc:113-174`, `dbio_read_var` uses `dbio_read_string` for strings and that reader removes only LF. The managed oracle ran admission and a probe with tag `2` followed by the raw bytes `hello\r\r\n` in a disposable `Test.db` copy. Both passed, including a length of seven for the string. Evidence is in `.tmp/conformance/toast-cr.xml`.

Barn `db/format/reader_value.go:70` strips both CR and LF from the string line. `db/format/writer.go:278` also rejects a real MOO string ending in CR because it uses the structural line writer. String values should round-trip both trailing CR bytes, while embedded LF must still be rejected as a record delimiter.

`go test ./db/format -run '^(TestCheckpointStringPreservesTrailingCarriageReturns|TestCheckpointFormatRejectsLineBreaks)$' -count=1` confirmed that the reader returned `hello` and the writer rejected `hello\r\r` before the change. After using the existing database-string writer and removing only LF on value reads, the same test command passed. Embedded and trailing LF still fail without replacing the previous checkpoint.

PR #1532's initial build failed in `TestReadValueStringsKeepTheirTextAfterLaterReads`: it explicitly expected CR trimming in one string. The assertion now expects the retained CR while still checking all previously loaded values after the buffer is reused.
