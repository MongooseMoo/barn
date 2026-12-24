<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2520 with focused coverage | Evidence: TestIdenticalAfterPropertyEdit failed on materialization before the fix and the identity tests now pass. Median 4000-entry BenchmarkLocalPropertyEdit timings over three sets of 200 operations fell from 2312400 to 1115 ns for maps and 91052 to 1064 ns for lists.
- [ ] Publish the issue fix to a separate PR against master
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
perf/store: changing one key or element of a property compares the whole old and new value (1.6 ms per write on a 4000-key map; 21x slower than Toast on a 500-element list)

## State
The focused regression passes.

## Decisions and why
Preserve exact identity including map insertion order, float bits and case. Look for a changed value before materializing any data. The property write benchmark exercises the existing transaction path.

## Surprises
TestIdenticalAfterPropertyEdit reproduced list materialization. The Windows store benchmark spent a median 2,312,400 ns per edit of a 4,000-entry map before the change.

## Next step
Follow the PR checks and verify merge and issue closure.
