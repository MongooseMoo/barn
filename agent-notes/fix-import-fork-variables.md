# Keep a fork body's whole-verb variables when loading a task

Plan: "Make it so!"

## Goal

A task Toast saved inside a fork body keeps every variable of its verb after
Barn loads and saves it, as it does in Toast.

- [x] The new test passes | `go test ./engine -run TestReloadedForkBody` | Done when: ok
- [x] Related tests pass | `go test ./compiler ./vm ./db/format` | Done when: ok
- [ ] The live world's tasks match | `barn offline-checkpoint --db src.db` | Done when: the 82 task records no longer differ in Toast
- [ ] CI is green | `gh pr checks --watch` | Done when: no failing check
- [ ] Merged | `gh pr view --json state` | Done when: MERGED

## State

Fix in `compiler/native_import.go` and `compiler/lower.go`, test in
`engine/toast_task_export_test.go`.

## Decisions and why

- A saved frame inside a fork body names the body's vector. Barn compiled only
  that vector, so variables the body does not mention had no slot and were
  dropped: `tid` in `fork tid (...)`, and any the verb set before the fork.
  task_stack() with variables shows them.
- The body is now lowered with the whole verb's variables declared first. The
  built-in variables are left out: the frame holds those outside its locals.
- The same comparison showed a waif verb's `verb` variable written with its
  ":". Toast keeps the ":" only in the activation (execute.cc call_verb2), so
  the export now leaves it out; test `TestExportedWaifVerbVariableHasNoColon`.
- Two tasks still differ in `player`; pull request 2400 fixes those.
- Limit: a fork-body task saved by an earlier Barn in Barn's own frame form is
  matched against its recompiled program, whose variable list has changed.
  Tasks saved in Toast's form, the normal case, are not affected.

## Next step

Open the pull request, then merge once CI is green.
