<!-- codex-stop: 01a24dbf-2b8a-7d83-bbae-c706dcbbf141 -->
- [x] Implement safe string append character-length cache preservation | Evidence: `TestStrAppendCharLenCache` passed with the cache initialized on safe copy, grow and reuse cases.
- [x] Add regression coverage and benchmark for both storage paths and invalid UTF-8 joins | Evidence: `types/str_append_charlen_test.go` checks 42 subtests and benchmarks ASCII, UTF-8, split UTF-8 and fresh five-byte ASCII append-and-length loops.
- [x] Run the authored test file and benchmark | Evidence: `PASS`, `ok github.com/MongooseMoo/barn/types 7.989s` for the focused regression and three benchmark samples per case.
- [x] Draft PR text | Evidence: See PR draft below.
- [ ] Commit the issue changes and task note
- [ ] Monitor the coordinator-published PR and repair issue-specific failures

# Barn issue #1963

## Goal

Preserve the cached character length safely when appending strings.

## State

Ready for the coordinator to commit and publish. The VM's string addition calls `Value.StrAppend` in `vm/op_arith.go` and the `length` builtin reads `Value.StrCharLen` in `builtins/strings.go`. Before the fix, both append returns left the cache unset, so `types/strchars.go` counted the accumulated bytes again after every append.

The regression reproduced cache misses on all three tested routes into the storage paths. The ASCII buffer-reuse case reported `cached count before length read = 0, want 3` before the fix. The same regression passed after the fix.

The initial four-byte limit left a fresh five-byte suffix uncounted and the result cold. The added regression failed on all three storage cases. The reuse case reported `cached count before length read = 0, want 7`. The final implementation passes those cases and keeps an uncached prefix lazy. Against the four-byte limit, median time for 1,000 fresh five-byte appends fell from 2,415,565 to 262,345 ns/op. For 10,000 appends it fell from 227,820,600 to 2,473,562 ns/op.

## Decisions and why

Keep the sum when the accumulator count is cached and the boundary cannot complete a UTF-8 sequence. Reuse `strRep.charCount` to read or compute the suffix count. Leave a cold accumulator and uncertain boundaries lazy so append never scans a growing prefix.

## Surprises

The CLI issue lookup returned `connectex: An attempt was made to access a socket in a way forbidden by its access permissions.` The GitHub connector returned issue #1963 and its reproducer.

The default Go build cache returned `Access is denied`. Using a dedicated temporary `GOCACHE` allowed the regression and benchmark to run.

Staging the three issue files failed with `Unable to create 'C:/Users/Q/code/barn/.git/worktrees/barn-dec06-1963/index.lock': Permission denied`. The supported escalation returned `Rejected("approval request failed")`. The GitHub search for `head:dec06-campaign/1963` returned an empty result.

## Next step

The coordinator owns the commit and GitHub writes. Monitor the PR once published.

## PR draft

**Title** Preserve cached character lengths across string appends

Closes #1963.

Preserve the accumulator's cached character count when the append boundary makes the counts additive. Reuse a cached suffix count or count the bytes being appended. Apply this to both buffer reuse and copy-and-grow. A join that can complete a split UTF-8 rune gets its exact count on the next length read. An append with an uncounted accumulator keeps its count lazy.

The focused regression checks cache propagation in the string-copy, buffer-growth and buffer-reuse cases, including fresh chunks longer than four bytes. It checks raw bytes, unchanged aliases, invalid bytes that remain invalid and split sequences that join into valid two-, three- and four-byte runes.

`go test ./types -run '^TestStrAppendCharLenCache$' -bench '^BenchmarkStrAppendThenCharLen$' -benchmem -benchtime=200ms -count=3` returned `PASS`. Median local benchmark results on Windows amd64 follow.

| Chunk pattern | Appends | Before (ns/op) | After (ns/op) |
| --- | ---: | ---: | ---: |
| ASCII | 1,000 | 515,516 | 111,143 |
| ASCII | 10,000 | 46,137,960 | 1,532,739 |
| UTF-8 | 1,000 | 3,008,755 | 136,202 |
| UTF-8 | 10,000 | 295,718,800 | 1,456,630 |
| Split UTF-8 | 1,000 | 1,549,786 | 855,219 |
| Split UTF-8 | 10,000 | 147,607,850 | 79,330,800 |

Fresh five-byte ASCII suffixes took 262,345 ns/op for 1,000 appends and 2,473,562 ns/op for 10,000 appends, with a length read after every append.
