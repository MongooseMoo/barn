<!-- codex-stop: 01a22d2e-334a-7b32-9fc0-33c2f206aec0 -->
- [x] Fix the repeated copies when reading appended MOO strings. | Evidence: TestAppendedStringReadDoesNotAllocate failed with 1 allocation on master and now passes with 0.
- [x] Compare before and after on the same benchmark and exercise append aliases. | Evidence: BenchmarkAppendedStringRead went from 1 to 0 allocations at every size, and both focused race tests passed ten repetitions.
- [ ] Open one focused PR and verify its required GitHub checks.

# Goal

Resolve Barn issue #1412 in its own PR. Stop with the verified PR open.

# State

`types/str.go` returns a Go string over the initialized bytes. `appendRep` only writes after the end of that range, after winning the atomic watermark claim. A branch that loses the claim copies the prefix into its own buffer.

`benchstat` compared ten samples per revision at 32 bytes (34.080 to 1.704 ns/op), 1 KiB (200.850 to 1.719 ns/op) and 16 KiB (2,480 to 1.949 ns/op). All three changed from one allocation per read to zero. The benchmark measures the accessor with a retained result. The focused `go test -race` command passed both allocation and concurrent append tests at `-count=10`.

# Decisions and why

Selected #1412 among the current open performance reports. It is a high-severity allocation issue on the VM string accessor with a cost proportional to string length on every affected read. The stronger historical property memo report already shipped through #1347. The latest 16-player goodput artifact shows 691 commands/s and 142.08 ms p99, versus #969's reported 352 commands/s and 288.7 ms p99. The admission ledger has a separate lifetime-debt contract in the scheduling design.

# Surprises

The existing append representation already atomically claims the unpublished suffix. Its aliased prefixes must remain stable when the winner appends in place and when a losing branch copies.

The first zero-copy version let the original `foo*bar` input resolve as the canonical verb descriptor after add or rename. `strings.FieldsFunc` and single-element `strings.Join` carried its pointer to the stored name. The builtins regression reproduced both incorrect successes. `validateVerbInfo` now clones the sole alias at the storage boundary, following the separate name allocated by Toast's `validate_verb_info`.

# Next step

Verify the verb descriptor regression, push the correction to PR #1513, and check its required GitHub checks.
