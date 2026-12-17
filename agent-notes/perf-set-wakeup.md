<!-- codex-stop: 01a27bcb-65fb-7433-8aef-40e126286c80 -->
- [x] Trace contention to the live Mongoose wakeup path and separate Barn defects from genuine dependencies. | Evidence: 03:24 UTC baseline, wake versus wake 41 attempts. #9655:wake:51-77 observes all ledger partitions before running the batch. #13232:settle:8 and :42 share a task guard. The restored WAIF regression reproduced two first readers conflicting through FindWaifClassProperty.
- [x] Fix it via the hub MCP, check saved source and verify physics behavior. Fix confirmed Barn defects at source and PR any Barn changes. | Evidence: hub agent-notes/perf-set-wakeup.md, live readback, native callbacks, Barn PRs 2316 and 2318 merged after 33 checks each.
- [x] Checkpoint the live fix and compare isolated Barn workloads. | Evidence: 04:15:31 UTC checkpoint hash matched, cp-together and cp-split trials in /tmp/barn-capacity-1216/dec16. Ledger scan losses shrank, but eight-player goodput was flat and larger cohorts had command failures.

Plan: the goal below, "Reduce contention in set_wakeup on the live MOO for Q." Q's own words were not recorded.

# Goal
Reduce contention in set_wakeup on the live MOO for Q.

## State
Live Mongoose scheduler, electronics guard and registry changes are checkpointed. The merged Barn build exposes parallel_tasks and avoids first-read WAIF publications.

## Decisions and why
Use the Mongoose hub MCP for live changes. Keep load off production. Compare the same Barn executable and workload on disposable checkpoints.

## Surprises
The fork at #9655:set_wakeup:22 runs $physics:wake. The callback reads 16 ledgers before firing. All 15 wakeup retries involving say showed structure-changed for WAIFs. db/store/store_txn_waif.go:198 stages whole images when loaded property names lack tokens.

## Next step
Done for this change. Remaining delays include scheduler capacity and admission on say, with coupled heat and gas work still retrying.
