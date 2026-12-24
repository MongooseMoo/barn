<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Pin the tested managed port fix from moo-conformance-tests | Evidence: #364 passed the full suite and harness checks. Its first parent matches the prior pin.
- [ ] Publish the Barn PR and merge on green

# Goal
Prevent concurrent managed conformance jobs from claiming each other's ports during restarts.

## State
Job 159383105502 failed to bind 127.0.0.1:10957. Job 159389035208 passed the rerun. The original competing process is unknown.

## Decisions and why
Adopt the harness fix from moo-conformance-tests PR #364. Two sessions given the same candidates on head1 selected 10957 twice before the change and distinct ports afterward.

## Surprises
The existing Linux ephemeral port exclusion protects against automatic kernel assignments but leaves other managed jobs free to select the same number.

## Next step
Verify the new pin on the Barn PR and in the queue.
