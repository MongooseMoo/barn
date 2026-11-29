# ARM64 double-double rounding

## Goal

Preserve correctly rounded math results on ARM64 and repair the shared unit test failure blocking the Barn merge queue.

## State

Three unrelated PRs failed `TestMathCRFastPathIsCorrectlyRounded` on Linux ARM64 Go 1.27.1. The existing test reproduced all eight failures in a Linux ARM64 build under Debian QEMU. With the repair, that test passed all eight subtests. The constant checks, existing Toast edge fixtures and finite-to-overflow case also passed. The focused Windows AMD64 run returned `ok`, and its finite-to-overflow case passed.

## Decisions and why

The ARM64 compiler can fuse the multiply and add after inlining, giving the high term and the residual different rounded operands. Explicit float64 conversions keep the operands consistent in the shared sum and product helpers and in tan's quotient residual. Retain explicit residual `math.FMA` and reuse the existing product helper for the exp fallback.

## Surprises

The failing ARM64 disassembly showed fused instructions in multiple uses of the same source operand. The repaired standalone fast bodies add one or two arithmetic instructions without adding a branch or allocation. Hardware latency remains unmeasured. The before and after logs and disassembly are in Debian under `/tmp/barn-arm64-math-ci-review`.

## Next step

Verify the required PR checks and merge through the normal queue. Then recheck the existing PR heads that failed in the shared test against the corrected base.
