<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Determine the scatter boundary and available oracle evidence | Evidence: both 256-target IR variants returned nil validation error, and no exact managed 255-target oracle evidence was found
- [x] Verify confirmed compiler and IR behavior | Evidence: both source and direct IR accept 255 and reject 256, with or without rest, over ten race-enabled repeats
- [ ] Verify published checks if a repair is needed

# Issue 1399

## Goal

Verify count boundaries for scatter assignment in source and programmatically constructed compiler IR.

## State

The source parser rejects more than 255 targets. Both the ordinary lowerer and native layout reconstruction validate programmatic IR, but `validateNodeShape` only checks binding shape and rest count. The ordinary lowerer writes the target count as one byte, so no target count greater than 255 can be encoded.

## Decisions and why

Share the existing source parser bound with the IR validator. Check it after current binding checks to retain existing error precedence. The regression validates source parsing and the direct lowerer without executing scatter bytecode. It returned `ok github.com/MongooseMoo/barn/compiler 2.088s` over ten race-enabled repeats.

## Surprises

The no-rest sentinel separately wraps at 255. The exact source-level Toast outcomes for 255 targets with and without rest, each at exact and excess RHS lengths, were not found in the existing managed test inventory or task notes. The canonical managed launch failure is recorded in the issue 1423 note. Keep the 255-target runtime semantics open and avoid basing a behavior change on reading Toast source alone. Open #1616 changes the graph walk but retains the same node shape validator and traversal of scatter bindings.

## Next step

Publish the IR repair and watch CI. The body draft is at `G:/barn-sol-campaign/evidence/issue-1399/pr-body.md`.
