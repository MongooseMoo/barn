<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2571 with focused coverage | Evidence: The original race allocation check reproduced 1 versus 3 allocations. The exact shuffle and 100 focused race repetitions passed with the fix. The short trace benchmark reports zero allocations at 1 and 4096 arguments.
- [ ] Publish the PR
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
Resolve the allocation regression reported by RaceHunt for trace calls.

## State
The focused regression passes.

## Decisions and why
Keep the original input as a focused regression.

## Surprises
The reported race test measured one allocation with one argument and three with 4096.

## Next step
Follow the PR checks and verify merge and issue closure.
