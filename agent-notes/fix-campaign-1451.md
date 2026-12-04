<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Confirm the stale logger attributes at a real task producer. | Evidence: a real server hook and its nested verb emitted three server_log records with task_id zero and empty verb while task_id() returned 2.
- [ ] Publish the repair with a logging regression and measured setup allocation change.
- [ ] Pass CI, merge through the queue and verify issue closure.

# Barn issue 1451

## Goal

Bind task identity to log records with the current activation's verb, without building a child logger for tasks that never use it.

## State

Wave 17 cleared with 30 successful checks for each PR and only workstation Toast queued. All eight workstation runners remained offline.

`engine/task_factory.go:133` calls populateContextDependencies before the real server hook sets its verb. `engine/runtime.go:435-438` copies TaskID and Verb into an eagerly allocated child logger. The runtime sets the task ID at slice setup (`engine/task_runtime.go:359`) and the VM changes the activation verb as it enters and returns from nested calls. `builtins/system.go:683` uses Context.Logger to emit the actual server_log record. Explicit custom loggers are used in engine and builtin tests and should keep their current behavior.

Five baseline benchmark runs measured 14 allocations and 2,357–2,359 B per ordinary task creation and dependency setup with a JSON logger.

## Decisions and verification

Runtime slice setup and the VM already establish the task ID and activation verb before logging. Move attachment to Context.Logger so it reads those values at the call and does not allocate for unused loggers. Preserve explicit logger overrides and the default logger for contexts without a task ID.

Five focused runs emitted the expected outer, inner, outer verb sequence under the same nonzero task ID. The same five-run no-log benchmark measured 2 allocations and 1,696 B per operation after the change.
