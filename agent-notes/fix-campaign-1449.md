<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Confirm live in-frame unwind caller and focused regression | Evidence: both compiled MOO cases return 7 but report `pending finalizations = []`
- [x] Fix and verify finalization accounting | Evidence: focused test 10 repeats and race test 5 repeats returned `ok github.com/MongooseMoo/barn/vm`
- [x] Draft checked pull request for publication | Evidence: `G:/barn-sol-campaign/evidence/issue-1449/pr-body.md`
- [ ] Verify the published pull request matches its local commit
- [ ] Verify hosted CI and normal merge

# Issue 1449

## Goal

Preserve finalization candidates when an in-frame unwind discards live evaluation values.

## State

The real VM executes `create` and a verb calling `new_waif` as the first element of list expressions. Division by zero in the next element reaches the same-frame except or finally handler. Both cases return the expected 7 but leave `pending finalizations = []`. `handleErrorWithReason` at `vm/vm.go:1665,1678`, `Return` at `vm/stack.go:130` and `unwindJump` at `vm/control.go:415` directly replace the stack pointer and omit collection for the discarded live suffix. `popFrame` collects a terminating frame's remaining live values and cannot see these earlier discarded slots.

## Decisions and why

Use the existing pending-finalization collector for every slot in the dropped range and clear the range before changing the pointer. A guarded range keeps existing behavior for a target at or above the current pointer. The open coverage PR #1359 touches nearby error handling for coverage recording; PR #1577 changes only store publication of finalization closures. Neither implements this rewind.

## Surprises

An unwind jump keeps a copied operand stack in its pending finally reason. Clearing dead stack slots must preserve that copy for restoration. The existing root walk also sees pending reason stack values.

## Next step

Hand off the commit and PR draft. Verify the hosted unit, conformance and pinned Elle results before native integration.
