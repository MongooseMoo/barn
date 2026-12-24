<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2516 with focused coverage | Evidence: Six oracle error maps plus admission passed on Barn. The focused tests checked malformed hashes, per-lane minimums and existing bounds. Retain the #1265 limit of 64 MiB and ten rounds in both directions.
- [ ] Publish the issue fix to a separate PR against master
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
argon2() accepts memory settings Toast rejects, writes hashes Toast cannot verify, and raises where Toast returns an error map

## State
The focused regression passes.

## Decisions and why
Keep this fix independent of other issue branches. No deployment.

## Surprises
None yet.

## Next step
Follow the PR checks and verify merge and issue closure.
