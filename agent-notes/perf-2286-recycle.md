<!-- codex-stop: 01a27bcb-65fb-7433-8aef-40e126286c80 -->
- [x] Trace the normal recycled ID workflow and its dependencies. | Evidence: builtins/objects_hierarchy.go called beforeCoarse for both functions. store_txn_objects.go already builds inherited slots and child deltas, and store_txn_commit.go compares createdOver with the live tombstone.
- [x] Implement transactional numbered selection and recreation. | Evidence: TestTransactionalRecreateRetriesAndInitializesOnce reported results=[#3 #4] attempts=3 conflicts=1 and checked no gate holds.
- [ ] Check concurrent IDs, protection and retry effects and commit changes.

# Goal

Remove the exclusive gate from the normal numbered next_recycled_object and recreate workflow in #2286.

# State

Normal numbered creation can reuse the existing detached publication image and creation conflict check. ID selection also depends on the absence of any earlier free number.

Two concurrent VM invocations selected the same hole before either could recreate it. After retry each returned a different number and the inherited initialize increment was visible once per child. Protected owners and classes, old snapshots, exact staged IDs, earlier and unrelated recycles, reset and the same-slice recycle fallback passed the first focused run.

# Decisions and why

Use the directory bitmap to skip occupied prefixes, the snapshot history when topology advanced, and record a predicate for validation. Preserve the staged allocation view. Keep live registry protection and same-attempt replacement of an already staged recycle on the original path.

# Surprises

Invalidating an object alone does not free its number. A reset can remove a hole from the numbered range without replacing its tombstone.

# Next step

Run the pinned Elle checks, race-check the same programs and check boundary renewal and authority revocation.
