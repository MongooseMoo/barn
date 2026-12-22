<!-- codex-stop: 01a29ca2-a552-76d3-b2aa-ba89fff73238 -->
- [ ] Measure verb-to-verb call cost and identify the main work
- [ ] Implement and test a worthwhile improvement in the isolated worktree
- [ ] Compare baseline and candidate with the same inputs
- [ ] Push and open a PR if worthwhile
- [ ] Check CI and merge when green

# Goal

Make calls from one Barn verb to another substantially faster.

## State

Profiling BenchmarkVerbCallShapes on the fetched master in perf/verb-calls-dec22.

## Decisions and why

Use the snapshot VM benchmark because it checks results and includes real calls.
Compare nested calls and calls that use arguments. Keep the same tick and frame semantics.

## Surprises

PowerShell needs quoted dotted test binary flags here.

## Next step

Compare CPU and allocation profiles with the call and return paths.
