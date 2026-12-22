<!-- codex-stop: 01a29b6b-c6c4-7c10-b392-9c42efbd4682 -->
- [x] Resolve #2423 in an isolated Barn worktree and verify string growth and reuse. | Evidence: TestStrAppendCapacity reproduced all four reported capacities before the change and passed afterward alongside the character cache and concurrent append tests.
- [ ] Push the fix and open a PR against master.
- [ ] Verify green CI, merge with history intact and confirm issue closure.

# Goal

Allocate exactly the bytes needed for the first concatenation and retain geometric growth for repeated right appends.

## State

The string addition paths at vm/vm.go:1045 and vm/op_arith.go:72 call StrAppend. The fallback at types/str.go:361 now rounds up only when extending a previous append result.

BenchmarkStrAppendGrowth runs 20,000 operations in each direction. Five alternating samples per version on one Windows amd64 core gave median prepend times of 85.28 ms before and 56.37 ms after, with allocated bytes dropping from 298.89 MB to 212.22 MB. Right append medians were 2.06 ms and 1.76 ms with overlapping ranges. The extra initial copy adds 16 bytes and two allocations per right append loop.

## Decisions and why

Use the existing left operand watermark to distinguish an accumulator from a plain string or splice. Measure the two directions directly in Go.

## Surprises

The character count and concurrent append tests needed two concatenations to reach spare capacity. Both retain their original reuse assertions.

## Next step

Publish the branch and follow the required checks and merge queue.
