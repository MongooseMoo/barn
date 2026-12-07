<!-- codex-stop: 01a24dbf-00d0-7301-94e1-4a6c284872f9 -->
- [x] Implement and verify the #1953 file_grep allocation fix | Evidence: both new tests reported PASS and the benchmark reported 2412 B/op and 9 allocs/op.
- [x] Include the fix, tests, benchmark and PR draft in the commit | Evidence: the coordinator can publish branch dec06-campaign/1953.

## Goal

Resolve Barn #1953 with a regression test and benchmark.

## State

The allocation regression failed on the original implementation with `file_grep allocated 1038 times for 512 nonmatching lines`. The 50,000-line baseline reported `31540220 ns/op`, `21004779 B/op`, and `101793 allocs/op` on Windows amd64 (`-benchtime=5x`).

The final focused run reported `PASS` for `TestFileGrepReusesScratchAcrossLines` and `TestFileGrepNonmatchingAllocations`. The benchmark reported `8176560 ns/op`, `2412 B/op`, and `9 allocs/op`.

## Decisions and why

Reuse scratch per scan. A matching line must still own its string after the scratch is reused. Fragmented lines can match near the end, so retain their quota-bounded prefix until the result is known.

## PR draft

Title: Reuse file_grep scratch buffers across lines

Closes #1953.

- Reuse line and fragment buffers across the scan and skip preserving the last fragment of a nonmatching line.
- Cover a match spanning read fragments, NUL truncation, result ownership, and allocation growth on nonmatching input.
- The 50,000-line Windows amd64 benchmark went from 21,004,779 to 2,412 B/op and from 101,793 to 9 allocs/op over five iterations. Both focused regression tests passed.

## Next step

The coordinator publishes and monitors the PR.
