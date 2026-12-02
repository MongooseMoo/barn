<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Reproduce and fix narrowed int64 literals on a runnable 32-bit target. | Evidence: Three values collapsed before the fix and the five-repeat Windows 386 run passed afterward.
- [ ] Verify affected behavior on both supported architectures and publish exact-head PR.
- [ ] Verify native integration and issue closure.

# Barn #1464 full-width integer literals

## Goal

Keep all 64-bit integer values intact when choosing whether to emit a small immediate opcode.

## State

The literal lowerer passes `int(v)` to the immediate helper before checking that v fits in a native int. On 32-bit Go, values such as 4294967296 truncate to zero and enter the small-immediate path. Other values correctly use the eight-byte OP_PUSH_INT operand.

The authored MOO parser-to-VM regression on Windows 386 returned 0, 1, and -1 for 4294967296, 4294967297, and -4294967297. The amd64 control passed.

## Decisions and why

Keep the existing immediate opcode range and verify full-width values through the compiled MOO producer. Prefer the existing wide encoding when an int conversion would lose bits.

Check the native int bounds before calling MakeImmediateOpcode. The existing eight-byte operand path uses the original int64. The test's positive and negative boundaries, small immediates, and a large value whose narrowed bits are outside the immediate range passed five repeats on Windows 386 (`vm 0.308s`) and Windows amd64 (`vm 0.242s`). Both runs used Go's native executable output under Windows with cgo disabled.

## Next step

Publish the independent PR and track its exact-head checks and eventual queue result.
