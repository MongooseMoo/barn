<!-- codex-stop: 01a27bcb-65fb-7433-8aef-40e126286c80 -->
- [x] Trace contention to the live Mongoose wakeup path and separate Barn defects from genuine dependencies. | Evidence: 03:24 UTC baseline, wake versus wake 41 attempts. #9655:wake:51-77 observes all ledger partitions before running the batch. #13232:settle:8 and :42 share a task guard. The restored WAIF regression reproduced two first readers conflicting through FindWaifClassProperty.
- [ ] Fix it via the hub MCP, check saved source and verify physics behavior. Fix confirmed Barn defects at source and PR any Barn changes.
- [ ] Checkpoint the live fix and compare isolated Barn workloads.

# Goal
Reduce contention in set_wakeup on the live MOO for Q.

## State
Fresh 03:24 UTC checkpoint matched remote. Isolated cp-wakebeforelarge-16 showed 71,941,842 wake retry ticks across 55 losses. Both baseline cohorts had failures and remain available under /tmp/barn-capacity-1216/dec16.

## Decisions and why
Use the Mongoose hub MCP for live changes. Keep load off production. Compare the same Barn executable and workload on disposable checkpoints.

## Surprises
The fork at #9655:set_wakeup:22 runs $physics:wake. The callback reads 16 ledgers before firing. All 15 wakeup retries involving say showed structure-changed for WAIFs. db/store/store_txn_waif.go:198 stages whole images when loaded property names lack tokens.

## Next step
Barn now carries the saved class definition identity into the first image. The regression permits both reads with no publication and rejects a stale effect after a real write. Compare matched checkpoints, run pinned isolation and CI, and address live wake contention through MCP.
