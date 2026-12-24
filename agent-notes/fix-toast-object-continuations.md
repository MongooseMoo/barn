# Tasks asleep inside create(), recreate() and recycle() cross between Toast and Barn

## Goal
Finish issue 981 now that the pinned Toast resumes these tasks (#2580). Fuzz
run 51649683451 still failed 222 of 520 toast-first programs, every one using
create, recreate or recycle, because Barn dropped the tasks at boot.

Plan: "Q's order for the work covers every fix it turns up: verified findings, red checks, flakes, bugs are built, PR'd and merged without asking." (standing order, AGENTS.md; turned up by the Toast fix, #2580)
- [x] Import: Toast's bf_create / bf_recycle state becomes Barn's continuation, directly and under call_function | Evidence: engine TestToastSuspendedObjectBuiltinTasksFinish passes on a file real Toast wrote
- [x] Export: Barn's continuation is written as Toast's state | Evidence: engine TestToastSuspendedObjectBuiltinTasksExportToastState passes
- [x] Anonymous objects stay refused (Toast writes an address) | Evidence: vm TestExportRefusesAnonymousObjectContinuation passes
- [x] Scripts no longer excuse failures for 981 | Evidence: scripts test_fuzz_cross_engine and test_cross_engine_checkpoint pass
- [ ] Merge: `gh pr merge fix/toast-object-continuations --repo MongooseMoo/barn --merge --auto`. Done when: `gh pr view` shows mergedAt
- [ ] Fuzz: `gh run view <first cycle after the merge> --repo MongooseMoo/barn --json jobs`. Done when: ToastCrossEngineCheckpoint has no create, recreate or recycle failure

## State
Code in vm/persistence.go. The engine test resumes a checkpoint a real Toast
wrote, exports it, compares each frame with Toast's, and resumes that too.

## Decisions and why
- create and recreate hold their result on the caller's stack in Barn and in
  the hook's frame in Toast, so import adds that slot and export removes it.
- Under call_function an exported recreate is named create: Barn's frame does
  not record which it was, and Toast continues both the same way.
- jepsen_checkpoint.py needs one task in Barn's own form (it corrupts the
  saved fingerprint), so invalid_body now creates an anonymous object.

## Surprises
- Going back to Toast needs a Toast build with MongooseMoo/toaststunt#28. The
  build the live game's profile names, 1a5957f, overruns its stack on a task
  suspended in recycle(); before this change the export left such tasks out.
  docs/going-back-to-toast.md says so.
