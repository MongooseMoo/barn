<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm WAIF maintenance contention and fix the measured part | Evidence: eight-sample benchmark pairs reported lower reader and writer acquisition waits in all three cohorts. The lock-scope regression passed 20 repetitions under the race detector.
- [ ] Verify hosted CI and archive benchmark and isolation evidence.

# Issue 1405

## Goal

Reduce measured WAIF registry or history maintenance contention while preserving each live snapshot.

## State

RegisterWaif and its weak cleanup take store.mu exclusively. Class property migration reads the same registry under the object store's read or publication lock. The due history heap is separately serialized by store.mu or store.mu plus commitMu. The final reader's release acquires store.mu exclusively once history can be dropped.

The bounded benchmark creates and removes 24 registrations per round, optionally renames a real class property, or publishes 24 WAIF properties with a held snapshot before releasing it. Independent reader and writer probes time the store lock concurrently. The eight baseline samples have raw output on the evidence volume. The observed writer wait was about 4 microseconds in registry maintenance, 7 microseconds with renames, and 0.3 milliseconds in the history-publishing/pruning cohort.

## Decisions

Give the weak class registry and history queue their own locks. Class walks keep the store publication barrier and take the registry read lock after it. Publish images under the existing store barrier and serialize history bookkeeping against pruning through the history mutex. Pruning samples the live-reader floor using the existing registration protocol and needs no object store lock.

## Surprises

History pruning lowered acquisition waits without a statistically significant change in maintenance time per round. Report those two measurements separately. Counts and weak cleanup still use the same registry, and the new regression keeps an intermediate snapshot unread until the older reader's release prunes the preceding image.

## Next step

Verify hosted checks and archive pinned isolation evidence.
