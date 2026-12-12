<!-- codex-stop: 01a2627b-688e-7ed1-932b-637e861e4800 -->
- [x] Verify existing ownership changes and measure issue-specific workloads | Evidence: #545 and #1387 are on master, and the pinned 16-player workload completed all 2,130 commands with the `privatizeCached` profile at 0.051% cumulative.
- [x] Record proven acceptance or verify an independent fix and its isolation | Evidence: full store race suite and same-revision merge-queue conformance passed. The acceptance record is the only changed file.

## Goal

Resolve property copy-on-write costs reported in #267.

## State

Master already includes #545, which makes `privatizeCached` shallow-copy the numbered image and leaves each mutation to detach its facet, and #1387, which lets a staged property write borrow large immutable private-slot slices with a staged overlay. The issue's first-write change and acceptance gates are verified on the measured tree.

## Decisions and why

The scalar/property publication fast path already shares the untouched verb and relationship facets on master. Open #2075 (#1928) broadens publication sharing for relationship and verb writes, and #2069 (#1870) specializes object creation and slot interning. These touch adjacent publication costs and are independent of the `.aliases` first-write path.

## Surprises

The 16-player in-process harness used the goodput workflow's pinned checkpoint and sound catalog, both matching the workflow checksums. It completed 2,130 commands with zero failures and zero unsettled commands. The `who` shape completed 217 commands with zero failures. The end-of-run `alloc_space` profile included loading and attributed 13 MiB flat (0.044%) and 15 MiB cumulative (0.051%) to `privatizeCached`. Even charging the entire sampled 15 MiB to just the measured cohort's approximately 5.02 GB of allocations gives roughly 0.32%, below the issue's 1% target. These are profile samples and an allocation-share check rather than a cross-version performance comparison. Raw evidence stays in the ignored `.tmp/cow-267/` directory because the checkpoint contains player data.

The full store race suite passed (`ok github.com/MongooseMoo/barn/db/store 13.502s`), including the immutability and private/shared facet tests.

The merge-queue run on the exact measured tree passed all four managed conformance shards and the [whole-suite aggregation](https://github.com/MongooseMoo/barn/actions/runs/48711322922/job/149738047461). Its logs show the pinned suite checkout and `14762 shard testcases = 14759 collected + 3 repeated admission`. The local attempt started with an incomplete admission context because WSL Git could not resolve a Windows absolute worktree pointer. Explicitly using the mounted Git directory returned the same revision as Windows Git. After verifying the exact merge-queue evidence, I stopped the redundant local attempt and confirmed its server exited.

## Next step

Coordinator closure. No implementation PR is needed for #267.

## Issue closure draft

The property copy-on-write change landed in #545 and #1387. The first staged property write shares immutable verbs and relationship data. The isolated slot write owns its changed data and can borrow unchanged slots. The open creation and publication PRs #2069 and #2075 address other paths.

On the pinned 16-player Mongoose mix, the workload finished 2,130 commands with zero failures or unsettled commands, including 217 `@who` commands. `privatizeCached` accounted for 0.051% of cumulative allocation samples against the 1% gate. The full store race suite passed. The [merge-queue conformance run](https://github.com/MongooseMoo/barn/actions/runs/48711322922/job/149738047461) passed on the same revision and checked that all 14,759 collected tests were represented across the shards.
