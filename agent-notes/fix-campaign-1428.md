<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Confirm reported relationships in current loading path | Evidence: bounded builder tests reproduced all three findings and a second repair still reconstructed cycles
- [x] Repair confirmed inconsistencies and verify bounded graph invariants | Evidence: 20 focused repeats and ten race-enabled repeats in `db/format`
- [x] Draft the checked change for publication | Evidence: `G:/barn-sol-campaign/evidence/issue-1428/pr-body.md`
- [x] Verify the published head matches the local commit | Evidence: #1608 GitHub head matches the checked branch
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

Hosted unit job 142700971579 found a valid continuation regression. The location detector reports both actual cycle members and objects whose location chain leads to one. The initial patch treated both alike and pruned reciprocal contents for the moving object. That changed which hooks ran after restore. The cycle cut must distinguish loop members from other objects and preserve the latter's reciprocal location links. The same CI job showed two new legacy parent-sentinel messages and two obsolete reverse-repair messages; preserve useful diagnostic order and omit those obsolete messages.

The revised location walk distinguishes cycle members from paths that enter them and retains reciprocal links for nonmembers. The known good checkpoint test `TestBarnMoveHookMiddleFrameCheckpointsAsToastContinuation` passed all hook stages five times (`ok .../engine 4.318s`). Focused in-memory checks, including the surviving incoming location and legacy cycle-path diagnostics, passed ten race-enabled repeats (`ok .../db/format 2.506s`). Parent sentinel normalization remains quiet. The exact Broken3 log check now omits two messages for reverse links that are no longer reapplied. Remaining semantic and diagnostic checks are unchanged.

The analogous bounded parent check confirmed that an already reciprocal feeder keeps its three parents. It also found that a true cycle member's alternate parents were erased (`cycle member #0 parents = [], want [3 4]`) because the cycle pass cleared every parent on that member. The revised parent walk retains edges outside the strongly connected component in their original order. The in-memory repair and lookup checks passed ten race-enabled repeats (`ok .../db/format 2.237s`).

## Next step

[PR #1608](https://github.com/MongooseMoo/barn/pull/1608) is published. Verify hosted CI run 46664003366, including the existing repair fixtures and conformance starting from healthy data.
