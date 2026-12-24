<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2483 with focused coverage | Evidence: TestPackagedProfileRegistry passed. All five archive checksums verified. Linux amd64 and Windows amd64 listed the packaged profiles from inside and outside the archive with a working registry override.
- [ ] Publish the issue fix to a separate PR against master
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
Release packaging omits the default registry used by barn list-profiles.

## State
The focused regression passes.

## Decisions and why
Keep this fix independent of other issue branches. No deployment.

## Surprises
None recorded.

## Next step
Follow the PR checks and verify merge and issue closure.
