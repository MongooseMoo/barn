Plan: Q's order (2026-12-18): "Go through and measure every single builtin in a loop against toast? find which of ours are slower, then launch subagents to speed them up in worktrees and pr their work."

- [x] Measure every loopable builtin against Toast with `python scripts/bench_differ.py --corpus experiments/2026-12-18-builtin-bench-vs-toast/corpus.txt --repeats 5`; Done when per-call.md ranks every workload | Evidence: experiments/2026-12-18-builtin-bench-vs-toast/per-call.md, 165 workloads, 5/5 samples each
- [x] Launch one subagent per slow group in its own worktree with `Agent(isolation: "worktree")`; Done when all nine groups below have a running agent | Evidence: nine async_launched agents 2026-12-18 21:08 (builtin-call-overhead, run-gc-memory-usage, object-scan-builtins, server-info-builtins, object-mutation-builtins, object-read-builtins, value-builtins, task-frame-builtins, crypto-builtins)
- [x] Each subagent opens its PR to master with `gh pr create --repo MongooseMoo/barn`; Done when every group has an open PR or a measured reason no change helps | Evidence: #2356 call overhead, #2350 run_gc, #2354 object scans, #2351 server info, #2357 object mutation, #2358 object reads, #2353 value builtins, #2355 task frame, #2352 crypto; #2359 fixes the anonymous-create max_object divergence found on the way
- [x] Check each PR's before/after numbers against the corpus with `python scripts/bench_differ.py --corpus <subset>`; Done when each PR's claimed speedup is reproduced | Evidence: full corpus rerun on master 813bfa40 (after.md): run_gc 1,290,034 -> 1,487 ns, server_version 6,273 -> 110, equal 627 -> 180, callers 775 -> 394, task_id 115 -> 82, argon2 1,546,887 -> 462,748, chparent 12,852 -> 9,090, verb_info 513 -> 362; slower-than-Toast workloads 124 -> 106 of 170; none more than 15% slower than before

# Builtin speed vs Toast

## Goal
Q (2026-12-18): "Go through and measure every single builtin in a loop against toast? find which of ours are slower, then launch subagents to speed them up in worktrees and pr their work."

## State
- Measured: experiments/2026-12-18-builtin-bench-vs-toast/per-call.md (165 workloads, 120 slower than Toast net of loop cost).
- Subagents dispatched, one per group below, each in its own worktree, each opening its own PR to master.

## Groups dispatched
1. builtin-call-overhead: ~90 ns per call over Toast on zero-arg builtins (task_id 27 vs 115 ns) and math builtins.
2. run-gc-memory-usage: run_gc 1.29 ms vs 32 ns; memory_usage 4.6x.
3. object-scan-builtins: recycled_objects, next_recycled_object, players, locate_by_name, owned_objects.
4. server-info-builtins: server_version 112x, queue_info, waif_stats, pcre_cache_stats, connected_players.
5. object-mutation-builtins: chparent(s), create anon, move, add/delete_property, clear_property, set_player_flag, set_property_info.
6. object-read-builtins: properties, verbs, children, ancestors, parents, descendants, locations, isa, respond_to, property_info, verb_info, is_clear_property, is_player, valid, parent.
7. value-builtins: equal, reverse, listappend, setadd, listdelete, decode_binary, length(str), strtr, match, rmatch, substitute, rindex, parse_json, generate_json, value_bytes, tofloat, maphaskey, url_*.
8. task-frame-builtins: callers, pass, verb call, task_local, set_task_perms, seconds_left, raise, new_waif.
9. crypto-builtins: string_hash, string_hmac, binary_hmac, argon2, argon2_verify, salt, crypt.

## Decisions and why
- Ratios are net of the empty-loop cost so VM loop speed does not hide or inflate builtin cost.
- Builtins with server-level side effects were not looped (list in per-call.md).

## Next step
None: every PR merged (#2350-#2359, #2361, #2379) and the full corpus rerun is in after.md. Open items for Q: conformance PR #348 merge (with a merge commit; Barn pins its branch commit), internal/argon2 is a copy of golang.org/x/crypto/argon2, equal() on a self-identical list holding NaN differs from Toast by Barn test design (not checked against Toast). The memory agent's barn eval walk differed between runs in 56-59 lines; all are the network_state property, whose value is a map keyed by waifs, and every differing line holds the same entries in another order. Toast orders waif map keys by address (src/utils.cc compare(), TYPE_WAIF) and Barn by each waif's identity token (types/map.go toastMapCompare), so that order is arbitrary in both engines by design: not a defect.
