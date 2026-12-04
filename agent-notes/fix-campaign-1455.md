<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Verify both catalog lock paths and scheduler reads on post-#1542 master. | Evidence: Unfinished copies its own index under unfinishedMu; both callers hold unrelated m.mu while checking task state. Two scheduler predicates read StmtIndex outside task.mu.
- [ ] Publish the repair and focused verification.
- [ ] Pass CI, merge through the queue and verify issue closure.

# Barn issue 1455

## Goal

Allow task registration while queue reads inspect an unfinished-task snapshot and protect the statement index reads used by the scheduler.

## State

Wave 15 cleared. All three PRs reported 30 successful checks, with only the workstation Toast comparison queued and all eight workstation runners offline.

## Decisions

Keep the exported StmtIndex field and its scheduler meaning. The checkpoint format uses explicit records and does not persist this state field.

`engine/task_manager.go:223-254` reads a copied unfinished index and the selected tasks' own locks. Holding the main catalog lock during this walk delays edits to unrelated tasks. `engine/scheduler.go:393,500` read the exported field without the lock that owns the other continuation fields. Capture the scheduler's status and saved-state predicate together under State.Mu. The repository has no assignment to StmtIndex, but a Go caller can still initialize the exported field.

Reviewed the Elle pin and evidence contract. The PR's normal Elle checks exercise scheduling and suspension through the VM; preserve their actual results.

## Verification

The baseline lock test failed with "unfinished-task queries waited for the main catalog lock"; the positive StmtIndex scheduling control passed. After the patch both tests passed ten times. The manager snapshot and individual task locks remain in place, and the scheduler uses one task lock to inspect status, VM and the legacy marker.
