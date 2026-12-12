# fix/boot-drops-object-continuation

## Goal

Barn boots a Toast-written checkpoint holding a task suspended inside a verb
that create(), recreate() or recycle() called (directly or via
call_function), dropping only that task with an ERROR record citing #981.
Decided by the lead: option (A) of the cross-engine plan, the same shape as
the 2026-11-10 ProgramMismatchError drop. Every other restore failure still
refuses the database.

## State

- vm/persistence.go: `toastObjectContinuation` recognises a native frame with
  builtin pc 2 and Toast's exact `bf_create data: oid = N` (create, recreate)
  or `bf_recycle data: oid = N, cont = 0` (recycle) line, directly or inside
  `bf_call_function data: fname = <name>`; convertNativeSnapshot returns
  `*ToastObjectContinuationError` for it before ConvertNativeFrame.
- engine/task_load.go: LoadSuspendedTasks logs
  `dropped suspended task: Toast create/recreate/recycle continuation (#981)`
  at ERROR (task_id, verb, verbloc, this, programmer, builtin, reason) and
  continues; the three record shapes share `savedTaskAttrs`.
- Test: engine/toast_suspended_object_builtin_import_test.go with the
  Toast-written fixture engine/testdata/toast-suspended-object-builtin.db
  (provenance in the .md). Red before the change (all five tasks refused the
  load), green after. A second test changes the create state line and checks
  the load is still refused.
- Conformance (suite branch checkpoint-object-continuation-drop, managed
  harness in WSL, linux build of this branch): object_continuation and
  startup_object_continuation tests 5/5 passed (admission included); the
  unchanged origin/master build failed the startup test with the boot refusal.

## Decisions and why

- Pc 2 and the exact state line are required so that only the #981 shape is
  dropped; other builtin state still reaches ConvertNativeFrame's refusal.
- Option (B) (converting create/recreate) is for when #981's Toast fix lands.

## Surprises

- A same-engine Barn restart never reaches this path: Barn writes these tasks
  in its own frame form (ExportNativeSnapshot refuses Toast's), so only a
  Toast-written checkpoint shows the refusal.

## Next step

Lead pushes; the suite branch lands first.
