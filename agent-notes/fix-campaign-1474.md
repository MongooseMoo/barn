<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Confirm #1474 and record its disposition. | Evidence: The writer/reader fixture reproduced both `identity/time` errors and passed after the shared conversion.
- [ ] Follow the fix through checks, merge, and issue closure.

# Investigate Barn issue 1474

The queued fork writer (`writer_task.go:66`) and suspended VM writer (`writer_vm.go:27`) round timestamps to the nearest Unix second with ties rounded up. Both round-trip comparisons truncate instead. A task timestamp at half a second should compare equal to the next whole second that Barn wrote and reloaded. Use the same conversion in both writers and comparisons, preserving checkpoint bytes.

`go test ./db/format -run '^TestTaskRoundTripUsesCheckpointTimestampRounding$' -count=1` wrote and reloaded a queued task at -2.5 seconds and a suspended task at 100.5 seconds. The writer retained the existing results, -2 and 101. Both comparisons returned `identity/time` before the change and the same test passed afterward.
