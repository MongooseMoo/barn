# fix/resume-value-gc-root

## Goal
1. Fix Barn so a resume() value (anonymous object) stays live across run_gc() before the resumed task runs (conformance test builtins/suspended_payload_lifetime.yaml::resume_value_keeps_nested_anonymous_and_waif_references_live; Toast gives [1,1,1], Barn gave [0,0,1]). Cause at file:line, fix, Go regression test.
2. Move .github/conformance-suite.sha from bf5bed3 to 2cb409f; run full suite as CI does; fix every new Barn failure.

## State
- Fix: StoreTxn.VisitStagedTaskRowValues (db/store/store_task_rows.go); run_gc hook adds the caller's staged task-row values to its roots before renewing (engine/runtime.go); collectParkedRoots visits them too (engine/gc_handshake.go).
- Tests: engine/run_gc_resume_value_test.go: TestExplicitRunGCKeepsStagedResumeValueLive (failed before: "anonymous resume value was recycled by run_gc before the resumed task ran"), TestParkedRootsIncludeStagedResumeValue (failed before with the gc_handshake change stashed: empty roots). Both pass after. go vet + go test ./engine ./db/store: ok.

## Cause (read from source)
- resume() (builtins/tasks.go:221-223) does not set the target's wake value; it stages a TaskRowQueued row carrying the value in the caller's transaction (StoreTxn.StageTaskRow, db/store/store_task_rows.go:156). The value reaches the target task (WakeValue) only when that commit publishes the row and the observer runs (engine/task_rows.go:35-43, scheduler.ResumeAtRow).
- run_gc's hook (engine/runtime.go:142-191) collects the roots of other tasks with collectExplicitGlobalGCSiblingRefs (runtime.go:157; reads each sibling's PendingWakeValue at runtime.go:786/840) BEFORE renewTransaction (runtime.go:185) publishes the staged row. At that moment the resume value exists only in the caller's staged taskWrites. The other roots are the caller's VM (payload = 0, so none) and the persistent property graph plus the txn's in-flight property graph (vm/anonymous_gc.go:566-577); none of them visits staged task rows. So the anonymous object is a recycle candidate and is recycled (vm/anonymous_gc.go:589-592).
- The WAIF survives because this sweep recycles only anonymous objects.
- Same class: the deferred sweep's parked-VM roots (engine/gc_handshake.go:108-120, collectParkedRoots) visit the parked txn's private property values, not its staged task rows.

## Decisions and why
- Fixed both consumers of a transaction's private roots (explicit run_gc and the deferred sweep's parked VMs), since both miss staged task rows for the same reason.
- Kept sibling collection before beforeSweep (unchanged ordering); added the staged rows as extra roots instead of re-collecting after the renew.

## Surprises

## Next step
- Read AGENTS.md/CLAUDE.md, find GC root set code.
