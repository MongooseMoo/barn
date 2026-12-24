# Stock Toast oracle with the create/recycle/move loading fix

## Goal
Q, 2026-12-24, chose "Publish and merge both": fix ToastStunt's crash on
loading a task suspended in recycle(), then pin Barn's tests to the fixed Toast.

Plan: "Publish and merge both (Recommended)" (the option Q chose, 2026-12-24)
- [x] MongooseMoo/toaststunt#28 merged into `mongoose`
- [x] lisdude/toaststunt#122 opened (mentions issue 114)
- [x] Both stock manifests, the manifest test and the two specs name the fixed commit
- [x] CI green and merged | Evidence: #2580 merged through the queue 2026-12-24 11:03
- [x] A fuzz cycle's ToastCrossEngineCheckpoint runs without "stack smashing detected" | Evidence: run 51649683451, no such line

## State
The pin is upstream 03af4fa plus two commits touching only `src/objects.cc`,
on branch `barn/stock-03af4fa-create-recycle-read` of MongooseMoo/toaststunt
(keep that branch: CI fetches the commit). options.h is unchanged, so its
checksum stays.

## Decisions and why
- Kept 03af4fa as the base rather than moving to upstream 2.8.1: only the
  fix changes, so any difference in a comparison comes from it.
- Toast read 8 bytes into a 4-byte int in bf_recycle_read. The cluster's
  runner image (GCC 13.3) aborts on it: 68 to 72 tests in each of three runs of
  ToastCrossEngineCheckpoint, reported as "Connection refused".

## Surprises
- Toast now restores the object value create() and recycle() continue with.
  `ErrToastLosesObjectContinuation` (vm/persistence.go, issue 981) says to
  remove its refusal once the oracle does that. Done on branch
  fix/toast-object-continuations (agent-notes/fix-toast-object-continuations.md).

## Next step
Watch CI, merge, then check the next fuzz cycle.
