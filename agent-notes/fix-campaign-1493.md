<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Confirm and fix the three reported admission issues. | Evidence: focused retention and drift tests reproduced the defects, then all three focused tests passed. The ordering benchmark improved on 1,024 candidates.
- [ ] Publish and verify exact-head PR CI.
- [ ] Verify two-parent queue merge and issue closure.

# Barn #1493 admission queue and ordering

## Goal

Release removed request pointers, reduce locked ordering work, and clear exact-zero reservation balances.

## State

`Request.Cancel` and `Controller.dispatchLocked` shrink the queue without clearing the vacated backing slot. `Controller.Order` looks up the principal for both comparator operands while holding the controller mutex and is called from the scheduler's ordering callback. `Reservation.settleLocked` subtracts non-integral weighted estimates without clearing their rounding residue when the last grant in the corresponding principal or class settles.

## Decisions and why

Reuse slice deletion with tail clearing. Copy ledger values and their dormant watermark handling under the admission mutex, then sort the index order stably outside that mutex. Zero a balance only when its corresponding active count reaches zero.

## Surprises

Three concurrent 1 ms estimates with weight 3 are enough to leave a nonzero floating-point remainder on final settlement.

## Next step

Ordinary grants and cancellation reproduced retained backing pointers on cancel and dispatch, plus `1.1641532182693481e-10` of service remaining in an idle class and principal. All three focused tests then passed five runs (`ok github.com/MongooseMoo/barn/internal/admission 0.557s`). The fixed stable ordering takes 168–169 µs/op on 1,024 candidates compared with 713–729 µs/op before, measured in three 600 ms runs each. The snapshot adds one allocation and increases memory from about 8,250 to 32,824 bytes per order in that fixture. Publish the pull request and monitor checks.
