# Release issue 981

## Goal
Fix MongooseMoo/barn #981 ("Toast cannot resume create, recreate or recycle after a restart, so Barn has no Toast form for those tasks") before v1.0.0, or record what blocks it.

## State
No Barn change. What remains of #981 is a ToastStunt defect; Barn's side is complete for the Toast that exists today and is covered by a passing regression test.

### Toast, checked 2026-12-18 after `git fetch --all` in C:/Users/Q/src/toaststunt
- `origin/master` (33335fa "Bump version to 2.8.1") `src/objects.cc`:
  - `bf_create`/`bf_recreate` keep a `Var`: lines 427-428 and 517-518 (`data = (Var *)alloc_data(sizeof(Var)); *data = var_ref(r);`), resumed at 454 and 538 (`r = var_ref(*data);`).
  - `bf_create_write` 546-549 prints `*((Objid *) vdata)`; `bf_create_read` 551-560 allocates `sizeof(Objid)` and scans one integer. After a restart the type field read at 454/538 is past the allocation, so the result is not an OBJ.
  - `bf_recycle` keeps a `Var` (833-834) and resumes from it (850); `bf_recycle_write` 961-967 and `bf_recycle_read` 969-986 use `Objid` the same way.
- `mongoosemoo/mongoose` (033824e) has the same code: `bf_create_write` 582-585, `bf_create_read` 588-593, `bf_recycle_write` 999-1001, `bf_recycle_read` 1007-1009.
- No Toast branch for this fix exists locally or on either remote (`git branch -a` matching 981/create/recycle: none).

### Barn on origin/master (dcc15779)
- Import: `vm/persistence.go:235-236` recognises Toast's exact create/recreate/recycle continuation (`toastObjectContinuation`, 390-420) and returns `ToastObjectContinuationError`; `engine/task_load.go:41-52` drops only that task with an ERROR record citing #981 and boots (from #2186). Every other native builtin continuation still refuses at `compiler/native_import.go:128`.
- Export: `compiler/native_export.go:33-34` refuses a frame with a builtin continuation ("builtin continuation has no Toast form"); `engine/task_factory.go:560` keeps it in Barn's frame form and logs "Toast could not load this checkpoint". Writing Toast's form here would produce a file stock Toast mis-resumes (integer from create/recreate, panic in recycle per agent-notes/cross-engine-checkpoint-coverage.md), so the refusal is correct until Toast is fixed.
- Fuzz lane: #2191 classifies these as `oracle-fails`/`converted`, not divergences.

### Tests run
- `go test ./engine -run "ToastSuspendedObjectBuiltin|ObjectBuiltin" -count=1 -v` in the worktree: TestToastSuspendedObjectBuiltinTasksAreDroppedAtBoot PASS, TestToastSuspendedObjectBuiltinWithOtherStateStillRefuses PASS. This is the regression test for the Barn side (loads engine/testdata/toast-suspended-object-builtin.db, written by a real Toast run).

## Decisions and why
- No Barn code change: every remaining "Done when" item of #981 is on Toast (a Toast patch off origin/master, proven on the managed harness, proposed to lisdude/toaststunt master and MongooseMoo/toaststunt mongoose) or depends on it (Barn converting both ways against the fixed Toast; the fuzz lane no longer accepting the refusal). The brief forbids pushing and PRs, and Toast is outside this Barn worktree.
- No conformance test added: no new behaviour was discovered; the Toast-side boot test noted in #2186's body is that PR's follow-up.

## Surprises
- `gh issue view`/`gh pr view` without `--json` printed nothing in this shell; `--json` works.

## Next step (Toast-side, needs an order)
Toast patch off origin/master in a toaststunt worktree, keeping the file format:
- `bf_create_write`: print `((Var *) vdata)->v.obj`.
- `bf_create_read`: `Var *data = (Var *)alloc_data(sizeof(Var));` scan into an `Objid`, then `*data = Var::new_obj(oid);`.
- Same for `bf_recycle_write`/`bf_recycle_read` (`cont = 0` kept).
- Anonymous objects (TYPE_ANON in `*data`) are written today as a pointer value; they need their own decision (issue text).
Then prove create/recreate/recycle resume after a restart on the managed harness, and in Barn remove the `ToastObjectContinuationError` drop and the export refusal for these three builtins, converting both ways.

## PR draft
Title: Record that #981's remaining work is a ToastStunt patch
Body: Adds agent-notes/release-issue-981.md. It records, from origin/master of ToastStunt and of MongooseMoo/toaststunt mongoose, that bf_create_read/bf_create_write and bf_recycle_read/bf_recycle_write still store an Objid where bf_create, bf_recreate and bf_recycle resume a Var, and that Barn already boots Toast checkpoints holding these tasks (drop logged at ERROR) and refuses to export them. Checked: go test ./engine -run "ToastSuspendedObjectBuiltin|ObjectBuiltin" passes (2/2). No Barn code changed; #981 stays open for the Toast patch.
