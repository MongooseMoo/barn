<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [ ] Resolve #2488 with focused coverage
- [ ] Publish the issue fix to a separate PR against master
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
Build and smoke-test release archives on each target platform before tagging.

## State
Manual workflow and native smoke driver implemented. The Windows loopback check observed look with CRLF and exit 0, then no bytes and exit 1 using the #2497 client. Eval, verb-code and obj-info exited 0 on a disposable sample with the #2501 archive.
The native smoke tests depend on the fixes for #2475, #2477, #2482 and #2483.

## Decisions and why
Exercise the release packaging script through a manual pre-tag workflow.
Use a directory as the named log file in empty-argument probes so even a
regression fails before listener reservation. Never create a draft or tag.

## Surprises
The organization runner list has no online macOS or Windows runners.

## Next step
Check the complete Linux and Windows archives together after the prerequisite changes land.
