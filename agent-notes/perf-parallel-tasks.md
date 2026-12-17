<!-- codex-stop: 01a27bcb-65fb-7433-8aef-40e126286c80 -->
- [ ] Expose Barn's parallel VM capability, PR and verify CI and integration.
- [ ] Verify the live wakeup behavior on the single-threaded engine and checkpoint for the Barn replay.

# Goal
Keep Mongoose's batch boundary on concurrent engines and avoid pointless queue waits on serial ones.

## State
The #9655:wake ledger scan no longer spans callbacks on the parallel engine. The unconditional suspension delays a single fire on the live serial engine.

## Decisions and why
Use the existing server_version features interface. The capability describes parallel execution support, independent of the configured worker count. Keep one engine task, actual deadline ordering and recovery.

## Surprises
Single private live wakes spent 1.35 to 2.48 seconds waiting after claiming their batch.

## Next step
Check the actual installed wake and replay the final live snapshot with the advertised feature.
