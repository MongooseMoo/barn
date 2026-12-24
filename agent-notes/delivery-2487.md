<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2487 with focused coverage | Evidence: All 26 tests in scripts/test_toast_reads_barn_db.py passed, including complete, missing-marker, wrong-ID and post-yield failure cases.
- [ ] Publish the issue fix to a separate PR against master
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
Verify generated checkpoint worlds reached their intended stopping point before comparing readers.

## State
The focused regression passes.

## Decisions and why
Keep this fix independent of other issue branches. No deployment.

## Surprises
None recorded.

## Next step
Follow the PR checks and verify merge and issue closure.
