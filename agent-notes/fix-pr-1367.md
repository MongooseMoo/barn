## Goal

Integrate Barn PR #1367 with master so its task-variable changes can merge.

## State

The merge conflict in `compiler/native_export.go` is resolved. Master already contains the compiler-limit, disconnect, and restored unassigned-local fixes for the old PR run's conformance failures.

## Decisions and why

Use the PR's shared continuation lookup for both checkpoint export and task-variable maps. Request the import tables through the boolean argument accepted by master's compiler API.

## Surprises

The old Jepsen run's gate was interrupted when its runner lost communication with GitHub.

## Next step

Run the PR and merge-queue checks on the integrated tree.
