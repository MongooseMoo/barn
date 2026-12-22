<!-- codex-stop: 01a29c98-c5b8-73b2-b634-cb25aa398ffd -->
- [x] Verify and fix the remaining issue #2297 with focused regressions. | Evidence: TestRetryKeysFromValidation failed in all four cases on master. All TestRetryKeys cases passed ten times with the race detector.
- [x] Publish the fix in a separate PR. | Evidence: #2462 targets master and closes #2297.
- [ ] Merge when green and confirm issue closure.

# Goal
Protect retries after keyed, movement and scalar conflicts without blocking unrelated publishers.

# State
Live issue #2297 is the retry issue. The initial branch name followed the crossed PR references. Use the issue body for delivery. The independent publication work is #2298.
PR #2310 fixed the unrelated waiter and crossed owner cases. The old db/store/store_retry_keys.go:44 filtered out map, relationship and scalar losses. The first PR build exposed a retry pointer through Conflicts(), changing equality for WAIF reports. Clear private hints on the existing detached copy. The unchanged TestValidationRecordsEachKindOfConflict and TestRetryKeys regressions passed five race repetitions after this correction.

Initial 32-player WSL TCP results using the pinned goodput checkpoint were 3.7 and 7.1 committed/s, p99 21.02 and 11.85 s against master 2.8 and 3.3/s, p99 28.88 and 25.55 s. All four completed without failures. Resident runs had failed commands (2 and 9 on the retry branch, 5 and 1 on master). These are pre-correction measurements, not proof of the issue's absolute performance target.

The original worker-starvation path has changed. engine/admission_test.go:36 holds one grant, submits four blocked tasks and checks an independent principal can dispatch with two workers. engine/admission.go:18 charges forks with a player to that player. profiles/barn/mongoose-outbound-off.conf no longer sets a one-per-programmer cap.

TestRetryKeysFromValidation reproduced four faults on current master. Real failed validations returned no reservation for map-key, scalar and relationship. A WAIF field reservation made a different field wait. Baseline resident measurements include an uncaught E_TYPE in #2700:scene_lines, line 82, on look for #2416.

The remaining loss paths on master are distinct.

- db/store/store_txn_mapkeys.go:459 reports ConflictMapKey with the property name. That name alone cannot distinguish two entries in one map. mapKeyState.reads and written carry the actual keys.
- db/store/store_txn_validation.go:198 reports a changed location as ConflictRelationship. db/store/store_txn_relationships.go:163 stages a move. The reservation check at db/store/store_retry_keys.go:162 skips a transaction with only staged relationships.
- db/store/store_txn_validation.go:78 validates scalar reads. db/store/store_txn_objects.go:202 stages a name change. The same publication check skips writes with only staged scalars.

# Decisions and why
Separate an object scalar from a relationship on the same object. Avoid treating every keyed update as a whole-map reservation. Keep the existing skip for unreserved input and preserve crossed-owner release before waiting. No measured link from the omitted keys to the reported 32-player plateau has been established.

# Surprises
The original PRs referenced each other's issue numbers.

# Next step
The VM requests reservations in engine/task_attempt.go:127. The validators emit ConflictMapKey, ConflictRelationship and ConflictScalar. The failed map key or WAIF field now travels with the conflict. The same overlap predicate covers acquisition, queue priority and publication. Whole writes conflict with all partial owners. TestRetryKeysPartialOwners covers case aliases, multiple simultaneous owners and a queued whole-map reservation. Next follow the separate PR through CI, including the reservation negative control, and compare workload results.
