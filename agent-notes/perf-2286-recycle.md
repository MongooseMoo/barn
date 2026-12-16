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

# Next step

The initial held and fault-valid-reads Elle histories are under /tmp/barn-2286-recycled. The protected run under /tmp/barn-2286-protected encountered a merge marker in engine/elle_workload_test.go:223 while generating negative controls. Its evidence is retained and the rerun uses the detached production revision under /tmp/barn-2286-protected-detached.
