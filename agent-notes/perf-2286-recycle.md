<!-- codex-stop: 01a27bcb-65fb-7433-8aef-40e126286c80 -->
- [x] Trace the normal recycled ID workflow and its dependencies. | Evidence: builtins/objects_hierarchy.go called beforeCoarse for both functions. store_txn_objects.go already builds inherited slots and child deltas, and store_txn_commit.go compares createdOver with the live tombstone.
- [x] Implement transactional numbered selection and recreation. | Evidence: TestTransactionalRecreateRetriesAndInitializesOnce reported results=[#3 #4] attempts=3 conflicts=1 and checked no gate holds.
- [x] Check concurrent IDs, protection and retry effects and commit changes. | Evidence: the protected VM retry and authority checks below passed in three race-detector runs. Both production changes are committed on perf/2286.

# Goal

Remove the exclusive gate from the normal numbered next_recycled_object and recreate workflow in #2286.

# State

Normal numbered creation can reuse the existing detached publication image and creation conflict check. ID selection also depends on the absence of any earlier free number.

Two concurrent VM invocations selected the same hole before either could recreate it. After retry each returned a different number and the inherited initialize increment was visible once per child. Protected owners and classes, old snapshots, exact staged IDs, earlier and unrelated recycles, reset and the same-slice recycle fallback passed the first focused run.

# Decisions and why

Use the directory bitmap to skip occupied prefixes, the snapshot history when topology advanced, and record a predicate for validation. Preserve the staged allocation view. A same-attempt replacement of an already staged recycle still retires the prior lifetime through the original boundary.

# Surprises

Invalidating an object alone does not free its number. A reset can remove a hole from the numbered range without replacing its tombstone.

profiles/barn/mongoose-outbound-off.conf enables PROTECT_WAIF_SLOTS. Leaving this mode on the original path would keep the measured gate hold. Revalidate weak reservations and publish registrations for newly recreated IDs with their object so an initializer cannot disqualify its own slot or poison a retry.

With protection enabled and initialize creating a WAIF on each new object, TestTransactionalRecreateRetriesAndInitializesOnce reported results=[#3 #4] attempts=3 conflicts=1 with two registered WAIFs and zero exclusive holds. TestRecreateRechecksParentAuthority and TestRecycledSelectionRechecksWaifReservations rejected a revoked parent permission and a late owner reservation.

The three-repeat race run completed db/store in 3.310s, builtins in 1.325s and engine in 1.281s. BenchmarkProtectedRecycledSelection used a dense prefix through #69256 and 32,769 reachable WAIFs, with #69257 free. Windows samples of the retained protected live lookup took 11837050/15900676/13279348 ns per lookup. The transactional lookup including a new snapshot and validation took 6952/6183/5896 ns, with 368 B and two allocations versus 19048 B and 15 allocations for live. The ratio of medians was about 2148. This is an isolated lookup benchmark, not gameplay latency.

# Recycled slot visibility after taking the gate

CI job 153381076399 reported an uncaught Invalid argument in recycled_slot_visibility. The managed WSL Toast run with capability_admission had 4 passes. Barn reproduced the same uncaught error with 1 failure and 3 passes. The standalone engine case logged a nonretryable E_INVARG conflict after reset_max_object.

The coarse recycled_objects read already owns the exclusive gate without marking live state mutated. builtins/objects_hierarchy.go then recorded a new optimistic selection that the same task invalidated by shrinking the allocation bound. Use live selection and recreation under that existing grant. The ordinary path still uses optimistic validation. Three focused engine runs passed with protection on and off, including competing recreations reporting results=[#3 #4] attempts=3 conflicts=1.

The first broad managed Toast session included generated next_recycled_object and recreate cases. Its WSL git context lookup could not resolve the Windows worktree path. The dedicated run used the Windows-resolved revision for admission evidence.

After the fix the managed Barn run recorded 58 passed, 417 deselected, 1 warning in 24.41s. The JUnit file .tmp/conformance/barn-2286-recycle-related.xml lists test_capability_admission, all three recycled_slot_visibility cases and the same test names as .tmp/conformance/toast-recycle-2286.xml (53 passed, 5 skipped). The warning concerned pytest record_property with xunit2. The focused race detector run passed all three repetitions in 1.318s.

# Earlier checker artifacts

The initial held and fault-valid-reads Elle histories are under /tmp/barn-2286-recycled. The protected run under /tmp/barn-2286-protected encountered a merge marker in engine/elle_workload_test.go:223 while generating negative controls. Its evidence is retained and the rerun uses the detached production revision under /tmp/barn-2286-protected-detached.
