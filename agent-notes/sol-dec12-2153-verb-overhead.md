<!-- codex-stop: 01a26c60-eae3-72b1-bd15-901db52fd988 -->
- [x] Verify live task stack observers and measure activation publication | Evidence: baseline engine cross-task test passed and push/pop median was 36.46 ns/op
- [x] Preserve live observation while reducing activation synchronization overhead | Evidence: focused race tests passed and push/pop median was 19.48 ns/op across five samples
- [ ] Publish a measured change and verify required CI and merge

# Live activation stack overhead

## Goal

Reduce the cost of publishing and removing activation frames in #2153 while keeping running tasks' live activation stacks available to other tasks.

## State

The VM mirrors each activation under the task-wide read/write lock. The same lock also protects status, waits, scheduling and persistence. A running task's live row can be observed by task_stack from another task. The queued_tasks display intentionally uses the slice-start frame while a task is running, and native callbacks share the task's activation depth.

Frame updates now use a separate mutex. Live inspection uses the current nested activation's programmer to check access and returns that activation. Queue output still uses the slice-start activation. Checkpoint and retry paths continue copying stable frame metadata, and callback depth and cleanup use synchronized accessors.

## Decisions and why

Measure a dedicated activation lock before changing publication cadence. Keep frame pushes and pops visible immediately. Combined queue and checkpoint readers must take the task lock before the activation lock. Restore native activation metadata before publishing the loaded task.

## Next step

Publish the measured activation change and verify CI and merge.
