# fix/restored-suspended-unassigned-local

## Goal
Barn passes server/suspended_unassigned_local_checkpoint_restart.yaml (restored_suspended_task_omits_unassigned_local) when Toast writes checkpoint and Barn resumes.
CI evidence: merge-queue run 46248172360, "Cross-engine checkpoint restart", phase "Toast writes, Barn resumes: suite tests": expected [0, 2], got [1, 2].

## Findings

### Toast behaviour (origin/master)
- New rt_env slots start as TYPE_NONE: src/eval_env.cc:43-44 (new_rt_env).
- Checkpoint writes every slot, including TYPE_NONE ones: src/execute.cc:3926-3935 (write_rt_env); TYPE_NONE writes only its type code, src/db_io.cc:367-369.
- Restore reads every slot back, TYPE_NONE stays TYPE_NONE: src/execute.cc:3938-3955 (read_rt_env), src/db_io.cc:170-172.
- queued_tasks(1) builds row[11] with make_rt_var_map, which skips TYPE_NONE slots: src/execute.cc:438-448; called at src/tasks.cc:2387 and 2430.
- So the restored task's row[11] has "assigned" but no "never" -> [0, 2].

### Barn divergence
- db/format/reader_value.go:115-116 decodes type 6 as types.Unbound (correct).
- db/format/reader_vm.go:296-299 builds the restored activation's RuntimeVariables map from every saved name/value pair, including Unbound ones.
- task/task.go:1393 returns topFrame.RuntimeVariableMap(), which (types/runtime_variables.go:26-27) returns that map as-is, so "never" is listed -> [1, 2].
- Barn's live path (RuntimeVariableSnapshot.ToMap, types/runtime_variables.go:10-19) and the fork path (task/task.go:1381-1384) already skip Unbound, like make_rt_var_map.

### Fix
db/format/reader_vm.go: the restored activation's RuntimeVariables is built with
`(&types.RuntimeVariableSnapshot{Names: envNames, Values: envValues}).ToMap()`, the
existing bound-only builder, instead of a map of every pair. frame.Locals still
holds Unbound for the slot, so execution is unchanged.

### Test fixture
engine/testdata/toast-suspended-unassigned-local.db (SHA256 4abe5298...8dff49): the
checkpoint Toast (build-release/moo, SHA256 61dd1799...) wrote in the toast-first
session for this test, captured by wrapping Barn's restart command to copy its {db}.
It has `never` / `6` and `assigned` / `0` / `2` in the task's rt_env. Provenance in
engine/testdata/toast-suspended-unassigned-local.md.
New test: engine/toast_suspended_unassigned_local_import_test.go
(TestToastSuspendedImportOmitsUnassignedLocal) loads it, restores the task, checks
ToQueuedTaskInfo(true)[11].

## Test results
- Red before fix: `go test ./engine -run 'TestToastSuspendedImportOmitsUnassignedLocal$' -count=1`
  `toast_suspended_unassigned_local_import_test.go:38: queued_tasks(1) variables=[... "assigned" -> 2, ... "never" -> <unbound>, ...] list the unassigned local never` FAIL
- Green after fix: `--- PASS: TestToastSuspendedImportOmitsUnassignedLocal (0.02s)`
- Cross-engine phase, narrowed. cross-engine-checkpoint.sh cannot be narrowed (no
  selection argument), so the same session it runs (scripts/cross-engine-session.sh
  toast-first, packaged Test.db/startup) was run with
  `-k "capability_admission or restored_suspended_task_omits_unassigned_local"`, Toast
  /root/src/toaststunt/build-release/moo, Barn built from this worktree in WSL:
  - before fix: `expected = [0, 2], actual = [1, 2]` ... `1 failed, 1 passed, 14683 deselected in 318.69s` (same failure as CI run 46248172360)
  - after fix: `2 passed, 14683 deselected in 367.89s (0:06:07)`
- gofmt -l db engine types task: no output. go vet ./...: clean.
- go test ./db/... ./engine ./task ./types ./builtins -count=1: all ok.
- go test ./vm: TestProfileSeparatesTasksWithTheSameStack (profile_test.go:63 "got 0
  samples") and TestSplicedCallsAndOneCodeTryDoNotAllocate (splice_args_test.go:142/153
  "0.01 allocations ... want 0") fail on this Windows host both with and without the
  fix (checked by reverse-applying the reader_vm.go diff and rerunning); not caused by
  this change, not investigated further.
