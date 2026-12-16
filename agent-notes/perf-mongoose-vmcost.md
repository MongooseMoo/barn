<!-- codex-stop: 01a27fe6-ec92-7663-9421-604edcb30118 -->
- [x] Isolate and measure a VM bottleneck from the Mongoose gameplay profile. | Evidence: res32Limit1225 used 52.84 of 436.71 sampled CPU seconds in startVerbCallResolved. Its callees included ResolveCallAt 20.67 s, ownCallArgs 9.40 s, copyCommandLocals 2.81 s. MOO profiles show #9768:_walk at 8.78% flat ticks and #1:filter at 21.64% cumulative.
- [x] Preserve MOO behavior, measure the change and commit the verified result. | Evidence: The new test reproduced a redundant nested copy, then passed. Three Linux race repetitions of the eight tests in verb_call_frame_test.go passed in 1.247 s. Nested call chains were faster in nine of ten pairs.

# Goal

Reduce single-core CPU costs for Mongoose (#2288).

# State

The 32-resident run had no measured failures or uncaught errors. There were 108 lost commits, 6390 preemptions and 453 s overlapping readmission waits. CPU evidence alone cannot explain player latency. Prior #2288 introduced masks, borrowed command values and two-site dispatch.

# Decisions and why

After an explicit command variable such as dobj, the first frame with no command slots owns a complete copy of all six values. Let deeper calls borrow that copy using the existing commandSource mechanism only when the frame has no non-local finalization roots. A child assignment detaches. Retry images retain their own copy. No changes to lookup, validation, ticks or permissions.

# Surprises

Of 2.91 s in copyCommandLocals, 2.66 s went to the explicit copy path. At vm/op_verb.go:771 commandSource previously stayed nil for all descendants after the first explicit reference, even through a frame which uses none of these slots.

BenchmarkVerbCallShapes, one CPU on Windows, 500 ms per sample, ten pairs alternating which binary went first. Both used the same new benchmark and real verb dispatch. Each iteration ran 1000 warmup calls and 100000 further calls to the outer verb, timed together. The nested_command case descends through three more verbs after setting dobj.

| Case | Original median ms | Changed median ms | Allocations both |
| --- | ---: | ---: | ---: |
| nested_command | 138.67 | 131.22 | 98 |
| unused | 38.70 | 37.84 | 27 |

The nested case took 5.4% less time by the ratio of medians. The unused control varied in both directions. Per-pair percentage reductions for nested calls were 5.40, 7.30, 4.39, 0.38, 6.19, 4.42, 5.46, -1.68, 3.15 and 5.40. These are microbenchmarks. Command variable propagation accounted for less than one percent of the whole original CPU profile.

# Next step

Parent handles PR delivery, CI and integrated play measurements.
