<!-- codex-stop: 01a29ca2-a552-76d3-b2aa-ba89fff73238 -->
- [x] Baseline current master and map dispatch, activation and loop costs | Evidence: vm-before.exe passed all 15 shapes. Profile of the earlier forwarding chain attributed 64.53% of CPU to call setup including resolution.
- [ ] Optimize resolution and ordinary frames, including borrowed arguments
- [ ] Execute eligible verb calls in register loops and improve wrappers, pass, getters, WAIFs and computed names
- [ ] Verify parity, isolation, race safety and compare VM and real Mongoose workloads
- [ ] Publish worthwhile changes and follow green CI through merge

# Goal

Make Barn verb calls substantially faster beyond PR #2456.

## State

Isolated worktree perf/verb-execution. Baseline includes the register loop builtin work.

## Decisions and why

Keep store validation authoritative and bytecode canonical. Measure each change against the same workloads.

## Surprises

Pinned Mongoose profile has background wake errors on master. Retain complete logs and distinguish from command failures.

## Next step

Use validated site observations in the running interpreter. Compare in C:/Users/Q/code/barn-verb-execution-data.
