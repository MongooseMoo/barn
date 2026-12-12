<!-- codex-stop: 01a26278-8451-7ef3-b416-50d59bc54736 -->
- [x] Compare established producer and consumer ownership against landed #2094 | Evidence: 12 alternating benchmark pairs and separate lock profiles
- [x] Verify queue behavior with focused race and managed conformance | Evidence: focused race selector passed three repeats; managed Barn reported 7 passed and 2 deselected with capability admission
- [x] Commit and draft coordinator handoff | Evidence: branch commit and draft below

# Goal

Reduce interference among ordinary input producers and lane workers on different connections.

## State

Established ordinary producers take a shared registry lock, then try the existing lane. Workers can select or become idle under the lane lock when neither queued ingress nor a transfer is outstanding. The bounded ingress path still handles contested and lifecycle operations.

## Decisions and why

Keep registry-before-lane lock order, the original priority insertion, and the queue storage methods. Keep synthetic lane retirement and disconnect selection on the exclusive path. The main router sets a flag across ingress receive and append so a worker cannot bypass an accepted priority input that is between owners.

## Measurements

Twelve alternating pairs measured eight-CPU pre-login input at 2,155 → 1,469 ns/op, 12/12 faster, and one-CPU logged-in eval at 29,384 → 27,629.5 ns/op, 10/12 faster. Eight-CPU logged-in eval was effectively unchanged at 32,865.5 → 32,683 ns/op. One-CPU pre-login increased from 1,480.5 to 1,521 ns/op, with 4/12 faster. Allocation counts remained one per pre-login operation, 73 per one-CPU eval and 75 per eight-CPU eval.

Separate eight-CPU profiles recorded worker queue-lock wait of about 1,073 ms over 349,310 pre-login operations before and 2.4 ms over 526,899 after. The logged-in profile recorded about 37 ms over 25,327 operations before and 16 ms over 27,542 after. These wait totals include Go benchmark calibration, so use the uninstrumented runs for throughput. Logged-in time remained dominated by work outside the queue lock.

## Verification

The shared-registry regression and the focused ingress/priority, completion, shutdown, flush, read-ahead, disconnect and queue-accounting checks passed three race repetitions. Managed Barn reported `7 passed, 2 deselected`, including capability admission, input-task completion and pre-login HTTP. The JUnit receipt is `/tmp/barn-1458-shared-producer.xml`.

## PR draft

**Title** Run established connection input under lane-local locks

Look up established ordinary producers under a shared registry lock and enqueue under the destination lane lock. Let established lane workers dequeue or go idle locally when earlier ingress is settled. Maintain the bounded channel and ordered fallback for contention, priority and lifecycle operations.

Matched benchmarks show faster eight-CPU pre-login input and one-CPU logged-in eval, near-neutral eight-CPU logged-in eval, and a small increase for the one-CPU pre-login control. The focused race and managed conformance checks passed.

Refs #1458.
