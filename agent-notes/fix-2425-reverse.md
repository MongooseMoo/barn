<!-- codex-stop: 01a29c8a-d561-7fb3-ac88-ecd07c1ff79e -->
- [x] Resolve Barn #2425 in an isolated worktree and measure the reported input. | Evidence: TestReverseStringCharacterBoundaries passed in barn-2425 and BenchmarkReverseString measured the change below.
- [ ] Push the fix and open a PR against master.
- [ ] Verify green checks, merge through the queue and confirm issue closure.

# Goal

Speed up reverse() on long strings without changing character boundaries or list reversal.

# State

The issue reports identical results on both engines. The regression was the jump from
329.2 to 1,142 ns per call at 128 to 129 bytes. The new loop copies bytes directly
on long single-byte strings and preserves the original bytes of each character otherwise.

Direct builtin medians in ns/op on Windows amd64, Go 1.27.4, Ryzen 9 5950X,
using five runs of 300 ms per size. Each measured one allocation per call.

| Bytes | Before | After |
| ---: | ---: | ---: |
| 78 | 234.6 | 228.9 |
| 128 | 329.2 | 340.5 |
| 129 | 1142 | 400.8 |
| 7936 | 67565 | 7932 |

# Decisions and why

The output slice is newly allocated and never exposed for mutation. Passing it
directly to the result string avoids a second allocation and copy. The short
loop skips the extra character count. List reversal is unchanged.

# Surprises

types/strchars.go caches inline character counts starting at 256 bytes.
The 128-byte median rose 3.4% with overlapping samples. The issue's 7,936-byte
input was 8.52 times faster in this direct benchmark.

# Next step

Publish against master and use the merge queue after CI passes.
