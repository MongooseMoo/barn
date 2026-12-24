<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2522 with focused coverage | Evidence: Managed WSL Toast and Barn matched on all ten replacement cases. With admission the Barn run had 11 passes. Focused Go replacement tests passed.
- [ ] Publish the issue fix to a separate PR against master
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
pcre_replace: a global empty match is replaced twice on Toast, and the first letter of the command does not have to be s

## State
The focused regression passes.

## Decisions and why
Keep this fix independent of other issue branches. No deployment.

## Surprises
None yet.

## Next step
Follow the PR checks and verify merge and issue closure.
