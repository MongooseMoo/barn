<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Confirm reported relationships in current loading path | Evidence: bounded builder tests reproduced all three findings and a second repair still reconstructed cycles
- [x] Repair confirmed inconsistencies and verify bounded graph invariants | Evidence: 20 focused repeats and ten race-enabled repeats in `db/format`
- [x] Draft the checked change for publication | Evidence: `G:/barn-sol-campaign/evidence/issue-1428/pr-body.md`
- [ ] Verify the published head matches the local commit
- [ ] Verify hosted checks and integration

# Issue 1428

## Goal

Keep startup object links reciprocal and acyclic, and preserve the order of valid relationships.

## State

The parsed object builders are repaired before property-slot resolution. `startup_repair.go:266–359` treats `ObjNothing` as valid in list filtering and the contiguous fast path, while it is meaningful only as an empty scalar location here. Initial cycle repair clears forward links but leaves their reverse entries (`378–395`); bottom-up repair at `722–751` restores them and can overwrite a valid location without removing the duplicate claim. In-memory graphs confirmed all three, including both pre-existing cycles and cycles formed by reconciling reverse-only claims. A second call repeated the cycle diagnostics rather than leaving a repaired graph.

## Decisions and why

Filter sentinels out of list membership and retain `ObjNothing` for scalar location. Remove the exact reciprocal edges associated with links a cycle pass cuts. Recheck cycles if reconciled reverse-only claims added forward edges. For competing containers, keep a valid scalar location or use the first container in established object order when there is no location. Compact lists in place to preserve valid member order. The established log messages remain in their respective repair phases.

## Surprises

Both inspected Toast source profiles reject detected hierarchy cycles. Barn's managed historical fixture checks cycle diagnostic text, and its Go fixture checks exact ordering. Local verification used only in-memory builders and lookup modes. It covers surviving link order, scalar sentinel retention, both existing and reverse-only cycles, duplicate claims, and a repair that makes no further changes when repeated.

## Next step

Publish the checked patch and verify hosted CI, including the existing repair fixtures and conformance starting from healthy data.
