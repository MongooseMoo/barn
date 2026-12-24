<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2513 with focused coverage | Evidence: TestStringFrontSlice measured 496 allocations in 512 slices before the change and passed afterwards. The direct Windows VM benchmark for 20,000 front removals went from median 747235700 to 1838400 ns/op across three single runs.
- [ ] Publish the issue fix to a separate PR against master
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
perf/types: every slice of a long string recounts its characters and adds a weak pointer (s = s[2..$] is 91x slower than Toast)

## State
The focused regression passes.

## Decisions and why
Keep this fix independent of other issue branches. No deployment.

## Surprises
None yet.

## Next step
Follow the PR checks and verify merge and issue closure.
