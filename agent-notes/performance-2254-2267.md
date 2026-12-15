<!-- codex-stop: 01a27738-e746-7ee2-9e5e-7c98af88c1f1 -->
- [x] Resolve the latest fourteen performance issues and open PRs | Evidence: GitHub PRs #2268 through #2281 each link one issue below. Their perf-* notes contain focused measurements and test evidence.
- [ ] Verify CI and preserve isolation histories
- [ ] Merge every PR and verify completed issues

# Goal

Resolve Barn #2254 through #2267 and land the changes on master.

## State

PR to issue mapping in order of opening

    2268 2257 merged and closed
    2269 2254 merged and closed
    2270 2258 merged and closed
    2271 2259 merged and closed
    2272 2256 merged and closed
    2273 2262 merged and closed
    2274 2264 merged and closed
    2275 2266 integrated, focused race tests passed
    2276 2261 merged and closed
    2277 2267 merged and closed
    2278 2263 merged and closed
    2279 2260 merged and closed
    2280 2255 queued after command hook integration
    2281 2265 merged and closed

## Decisions and why

Independent issue worktrees keep the changes separable. Use the master merge
queue and keep raw Elle results under ../barn-perf-evidence-2254-2267 by run.
Saved all fourteen initial passing PR runs. Each has three archives, ten
accepted histories and 26 rejected faults plus both lifecycle controls.
Retain the failed #2260 cohort separately under 49439635459.

## Surprises

Preserve object matching before do_command. The parser must recognize optional
scatter after invalid prefixes. The managed oracle and Barn both passed the
focused case. Retrying the failed Graphviz installation on #2270 passed.
Keep the CPU deadline reset before the owner sample in #2280.
When combining #2275 and #2277 clear the property mask at fast calls and
returns because these can restart dispatch without the generic invalidation.
Run 49439635459 held-go.log reports zero retries at
engine/elle_held_workload_test.go:336 because the room movers never observed
the readers. Exercise real task_stack reads before both moves so both retries
are required and keep unobserved reader coverage. The new paired cases passed
five runs under the race detector. Run 49444401785 passed including both
observed retries and two unobserved first-attempt completions.
The queue dropped #2272 when the Toast source fetch reset the connection.
The same head passed all restart jobs on its next merge run and landed.
Job 152216406247 on #2277 lost contact with runner Q-barn-wsl-x64-07.
GitHub listed zero steps, the last local worker completed two seconds
before assignment and no newer worker log existed. The cause is unknown.
The same PR head rejoined the queue after #2279. The controls then passed,
but the memory artifact upload in job 152259096725 failed with ECONNRESET.
The #2280 checkpoint upload in job 152261662008 failed with the same error.
GitHub did not retain the campaign artifact. New merge runs were initiated.
The #2277 retry passed the memory upload and race jobs, and reused the
earlier isolation pass for the identical tree from run 49461379599.

## Next step

The #2276 retry after the Go module proxy stream error in 49438180515 passed.
All fourteen initial PRs passed their required checks after corrections.
The integrated #2280 passed the focused command, engine and server tests
three times under the race detector and run 49454507582 has all three
Elle archives with the expected verdicts. The #2279 merge run 49459701973
matched the PR verdicts and is saved. The combined VM and transaction
tests on #2275 passed three race runs, including reading a property
across calls that change it. Track #2280 and the new #2275 run through
the queue. The issue links above identify the final publication records.
