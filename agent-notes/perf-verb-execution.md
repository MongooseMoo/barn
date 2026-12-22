<!-- codex-stop: 01a29ca2-a552-76d3-b2aa-ba89fff73238 -->
- [x] Baseline current master and map dispatch, activation and loop costs | Evidence: vm-before.exe passed all 15 shapes. Profile of the earlier forwarding chain attributed 64.53% of CPU to call setup including resolution.
- [x] Optimize resolution and ordinary frames, including borrowed arguments | Evidence: TestVerbLoopRetainsArguments, TestVerbCallFrameFieldsFromNewAndPooledFrames and TestMarkedCallRequiresCurrentDependencies passed.
- [x] Execute eligible verb calls in register loops and improve wrappers, pass, getters, WAIFs and computed names | Evidence: TestVerbLoopParity, TestVerbLoopRechecksTarget, TestVerbLoopGetterPermissions and TestVerbLoopRechecksProtectionAndDepth passed. First ten-pair comparison cut nested_score from 213 to 21 ms.
- [ ] Verify parity, isolation, race safety and compare VM and real Mongoose workloads
- [ ] Publish worthwhile changes and follow green CI through merge

# Goal

Make Barn verb calls substantially faster beyond PR #2456.

## State

The pinned profile showed 12.41% cumulative CPU under call setup. The VM now translates eligible small calls on the first back edge and validates all nested targets before each batch. Outside ranges, pure wrappers can use marked programs directly. Other activations can defer indexed arguments in VM storage.

## Decisions and why

Keep store validation authoritative and bytecode canonical. Decline speculative reads and checkpoint crossings. Keep existing frame layout for compatibility and avoid the unused fields altogether on successful pure calls. Use the normal property reader for terminal getters under the verb owner. Preserve the callee on errors.

## Surprises

Pinned Mongoose profile has background wake errors on master. Retain complete logs and distinguish from command failures.

## Next step

Check alternating receivers after moving the existence read ahead of the fast lookup. Compare the pinned workload at one and sixteen players. Follow the PR checks through the merge queue. Local evidence in C:/Users/Q/code/barn-verb-execution-data.
