<!-- codex-stop: 01a29ca2-a552-76d3-b2aa-ba89fff73238 -->
- [x] Measure verb-to-verb call cost and identify the main work | Evidence: startVerbCallResolved 43.45% cumulative CPU, NewSingletonList 96.42% of sampled allocation bytes in unused, nested_command, one and pass_one.
- [ ] Implement and test a worthwhile improvement in the isolated worktree
- [ ] Compare baseline and candidate with the same inputs
- [ ] Push and open a PR if worthwhile
- [ ] Check CI and merge when green

# Goal

Make calls from one Barn verb to another substantially faster.

## State

Profiles and benchmark binaries live under C:/Users/Q/code/barn-verb-evidence-dec22.

## Decisions and why

Use the snapshot VM benchmark because it checks results and includes real calls.
Compare nested calls and calls that use arguments. Keep the same tick and frame semantics.

## Surprises

PowerShell needs quoted dotted test binary flags here.

## Next step

Try a direct return for pure expressions after ordinary resolution, compilation,
depth and player checks. Fall back before observable effects. Compare with Step
and measure a loop inside an actual verb and the existing snapshot workloads.
