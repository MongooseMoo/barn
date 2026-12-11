<!-- codex-stop: 01a2627b-688e-7ed1-932b-637e861e4800 -->
- [x] Establish existing replay coverage and scope | Evidence: #426 closed, current implementation and docs inspected.
- [x] Verify eligible capture and offline replay with ordinary fixtures | Evidence: focused engine/store/CLI-package run exited zero; same bundle matched in a fresh process; effect, fork and invalid inputs were refused.
- [ ] Record results and acceptance limits

## Goal

Complete deterministic offline replay for narrow foreground failures in #427.

## State

Independent worktree from origin/master.

## Decisions and why

Reuse existing capture and runtime execution surfaces.

## Surprises

Current master has no task reproduction bundle or CLI. #426 is closed and its descriptor catalog separates determinism from effect ownership. Normal object reads can use aggregate memos and bypass ancestor loads, so recording and strict replay need to disable those memo lanes only for traced transactions. The trace hook retains immutable published images before a staged write privatizes them.

## Next step

Build the strict plain-value and object-image format, then bind it to a finalized eligible foreground attempt and the normal offline VM. The store touches require the pinned Elle evidence.

A foreground inheritance fixture captured and replayed the original time and random values. The catalog also classifies valid and tostr as ambient. A separate captured read list makes the recorded-absence case checkable when replay substitutes the original valid result. The focused run passed the same-bundle check and all four negative variants, including a read-list-and-image omission that exercises the runtime missing-read guard.

The staged-write variant, fresh-process check, missing-result and changed-builtin checks also passed. The refusal tests exercise real server_log and fork behavior and verify recorded reasons at the attempt boundary for failed commit, live writes, resumed commands, native seconds limits and renewal. The focused command reported engine, db/store and cmd/barn packages OK. The pinned checker JAR reported OK and Temurin 21.0.13.1 is installed. The PR's pinned checker must retain its explicit verdicts and raw histories. The CLI's functional path was verified through the production executor and a fresh test process.

The capture-off historical VM and real-workload comparisons and capture-on workload rates remain pending qualified idle arms. The real-workload harness now accepts a private replay-capture directory and reports counters. Existing #425 admission is using Empiricist, so this branch did not start additional heavy WSL experiments.

## PR draft

**Title** Replay eligible failed foreground commands offline

**Body** Add opt-in capture of eligible failed foreground attempts with immutable pre-write images, an ordered ambient-call tape, and native traceback and tick evidence. Replay one ordinary VM slice in a private reconstructed store and fail closed on missing images or divergent ambient calls. Focused regression tests cover fresh-process replay, captured and missing absence, missing and differing builtin results, staged writes, forks, and excluded effects. Refs #427.
