<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Verify both the default and explicit fuzz worker settings with a runner override. | Evidence: With BARN_FUZZ_WORKERS=8 the default test failed before the fix and both tests passed afterward.
- [ ] Publish and merge the test repair.

# Goal
Test the workflow default independently of runner configuration.

## State
The benchmark driver tests failed for #2508 on cluster-ci-7 with -parallel=8.

## Decisions and why
Remove the inherited worker count from the campaign test environment. Test the runner override explicitly.

## Surprises
The workflow intentionally supports both cases.

## Next step
Follow the PR through merge.
