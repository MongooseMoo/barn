# A task that wrote the live store loses its commit

Plan: "Make it so!"

## Goal

Running the world's own tests, tasks that had changed the live store directly
lost their final validation and could not be re-run, so MOO code got a plain
E_INVARG out of `suspend()`. No serial execution gives that.

- [x] The warning names the stale reads | `go vet ./db/store ./engine` | Done when: no complaint | Evidence: `StoreTxn.StaleReads` in the log line of `engine/task_attempt.go`
- [x] The cause is known and a test fails on it | `go test ./engine -run TaskKeepsItsReads` | Done when: the test fails without the fix and passes with it | Evidence: two of four cases raised E_INVARG before, all pass now
- [ ] CI is green | `gh pr checks --watch` | Done when: no failing check
- [ ] Merged | `gh pr view --json state` | Done when: MERGED

## Cause

`chparents()` and `renumber()` replay the task's staged writes onto the live
image, stamping each slot with the snapshot's timestamp. A later write that
restores the slot's original value is dropped, so the slot is no longer staged,
and the next read recorded that stamp as the version it saw. The final commit
then found the live version different. The replay now keeps the live version and
takes the live slot as the original.

## Next step

Rerun the world's suites that lost commits, then merge.
