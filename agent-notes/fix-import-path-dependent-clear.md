# Restore a variable Toast holds only on its stack

Plan: "Make it so!"

## Goal

A task Toast saved in the middle of an indexed assignment is restored with the
assigned variable, and can be saved again in Toast's form, at every call.

- [x] The new test passes | `go test ./vm -run TestCheckpointImportsTarget` | Done when: ok
- [x] Compiler, vm and checkpoint tests pass | `go test ./compiler ./vm ./db/format` | Done when: ok
- [x] Toast loads a real save Barn rewrote | `barn offline-checkpoint --db src.db` | Done when: no "Toast could not load" warning and Toast loads it
- [ ] CI is green | `gh pr checks --watch` | Done when: no failing check
- [ ] Merged | `gh pr view --json state` | Done when: MERGED

## State

Fix in `compiler/native_import.go`, test in `vm/checkpoint_indexed_assign_test.go`.

## Decisions and why

- Toast's OP_PUSH_CLEAR moves an indexed assignment's variable onto the stack.
  The import put it back only for variables in `site.Cleared`, which is empty
  when the clears depend on the path into the block (`site.ClearUnknown`). The
  variable was lost, and the next checkpoint could not write the task for Toast.
- The import now asks the saved frame: a variable it holds unbound, whose
  assignment operand is on the stack, gets that operand.
- One task left in Barn's form makes Toast refuse the whole checkpoint.

## Next step

Merge once CI is green.
