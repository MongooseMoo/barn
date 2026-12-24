<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2484 with focused coverage | Evidence: All three slot sizes, the WAIF control, generated histories and both database and VM fuzz seed corpora passed.
- [ ] Publish the issue fix to a separate PR against master
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
Compare uninterrupted worlds with their first and second reloads in generated checkpoint tests.

## State
The WAIF control detects 7 versus 42 and the generated histories pass with one and two reloads. Run both saved histories before the uninterrupted observation.

## Decisions and why
Keep this fix independent of other issue branches. No deployment.

## Surprises
The raw 11-slot seed failed on the first reload before #2496, reporting owner 110 instead of 106 at slot 6.

## Next step
Verify the PR checks, merge and issue closure.
