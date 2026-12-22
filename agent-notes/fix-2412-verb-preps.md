<!-- codex-stop: 01a29c75-220e-77c3-953f-01174f92c0be -->
- [x] Verify the issue examples on managed WSL Toast and reproduce the divergence on Barn. | Evidence: Toast 32 passed, Barn 12 failed and 20 passed.
- [x] Fix verb preposition handling and pass the same cases on Barn. | Evidence: make conformance with verb_prep_spellings.yaml from MongooseMoo/moo-conformance-tests#358 returned 32 passed, 2 deselected.
- [ ] Publish the regression and fix, follow checks, merge green PRs and verify issue closure.

## Goal
Resolve Barn #2412 in a worktree and merge on green.

## State
The validator at builtins/verbs.go:23 only looked up literal spellings or digits.
Both add_verb and set_verb_args use it. Handle a single hash, check the full
numeric input, then tokenize the first alias for named prepositions.

## Decisions and why
Keep the behavior matrix in moo-conformance-tests per CLAUDE.md.

## Surprises
The oracle accepts quoted words but rejects a quoted multiword phrase as a single word.

## Next step
Follow the test and Barn PR checks through merge and verify issue closure.
