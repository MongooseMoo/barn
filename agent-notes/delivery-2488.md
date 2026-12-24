<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2488 with focused coverage | Evidence: SHA256SUMS verified all five archives. Linux amd64 and Windows amd64 smoke runs passed.
- [ ] Publish the issue fix to a separate PR against master
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
Build and smoke-test release archives on each target platform before tagging.

## State
The release driver passed on Linux and Windows amd64 after #2475, #2477, #2482 and #2483 landed. Both saw the same system object before and after the dump, nine empty operand errors and the correct loopback bytes and exit statuses.

## Decisions and why
Exercise the release packaging script through a manual pre-tag workflow.
Use a directory as the named log file in empty-argument probes so even a
regression fails before listener reservation. Never create a draft or tag.

## Surprises
The organization runner list has no online macOS or Windows runners.

## Next step
Verify the five native jobs, required checks, merge parents and issue closure.
