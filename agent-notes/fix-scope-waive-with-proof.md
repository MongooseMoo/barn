# fix/scope-waive-with-proof

## Goal

Q's 2026-12-12 decision on the scope rule (option O2, question tool): an
automatic repair that removes lines from an existing Go test stays in scope
when the bound conformance proof passed (Toast green, Barn merge base red,
Barn head green on the same non-empty selection). Everything else in
scripts/automatic_fix_scope.py is unchanged.

## State

- scripts/automatic_fix_scope.py: out_of_scope() computes
  conformance_proves(evidence) once; the "removes N line(s) from Go test"
  reason is added only when that is false. Deleting or renaming a Go test
  file is still out of scope with or without proof. Module docstring states
  the rule.
- scripts/test_automatic_fix_scope.py: #2138's shape (production change plus
  20 removed test lines, proof passed) is in scope; #2134's shape (fuzz input
  plus 9 removed lines in vm/checkpoint_resume_test.go, no proof) is out with
  the removed-line reason; a failed proof (base green) keeps both reasons; a
  deleted test file stays out even with proof.

## Decisions and why

- Q, 2026-12-12 (question tool): "R6 scope rule: O2, removed Go test lines
  allowed when the Toast-first conformance proof passed (#2138 qualifies;
  #2134 still waits for Q)." This replaces, for proven changes only, the
  earlier rule that every PR removing existing Go test lines waits for Q.
  Toast arbitrates the rewritten expectations; #699-class oracle-only edits
  have no suite proof and stay parked.
- Known risk Q accepted with O2: a Barn-only test assertion (no Toast
  equivalent) could be removed alongside a Toast-proven change; the suite
  proves the new behaviour, not that the removed assertions were wrong.

## Surprises

- agent-notes/automatic-machine.md, where this decision belongs, is not on
  origin/master: it was added by the local master commit "All the notes",
  which is one of 42 local master commits not on origin. It could not be
  appended in this branch without creating the file (an add/add conflict
  with local master). The decision is recorded here instead; the lead
  appends it to automatic-machine.md's "Decisions and why" section on the
  checkout that has the file.

## Next step

- Lead pushes and opens the PR. Live check after merge: re-run the scope
  step on #2138 (should print "In scope"); #2134 must still print the
  removed-line reason.
