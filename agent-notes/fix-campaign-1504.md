<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and fix Barn #1504 | Evidence: TestRelativeHeadingLargeCoordinates returned zero or incorrect elevations before the fix, and the focused test passed after the fix.
- [ ] Publish PR and verify green CI
- [ ] Verify two-parent merge and issue closure

# Barn #1504

## Goal

Fix relative_heading overflow and deliver through the merge queue.

## State

The builtin catalog exposes `relative_heading`, and its registration in `builtins/math.go:624` dispatches valid list arguments to `builtinRelativeHeading`. At line 556 the implementation squares finite deltas before computing elevation, overflowing to infinity for a large horizontal delta and producing zero elevation. Subtraction at lines 548–550 and the final horizontal norm can also overflow with finite coordinates. Common scaling by a power of two preserves the angles.

The stock WSL Toast source at `/root/src/toaststunt/src/numbers.cc:917` uses the same square-and-sum formula. This is a Barn numerical correctness regression with analytically known angles. Existing PRs do not change the math implementation.

## Decisions

Use Hypot for the horizontal norm. Scale all deltas together if subtraction or the norm would overflow, and preserve finite horizontal deltas for the azimuth so vertical overflow cannot erase a tiny horizontal direction. Preserve the existing degree conversion and integer truncation.

## Next step

Publish and watch the PR checks.
