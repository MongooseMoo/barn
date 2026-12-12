<!-- codex-stop: 01a2627b-688e-7ed1-932b-637e861e4800 -->
- [x] Establish existing replay coverage and scope | Evidence: #426 closed, current implementation and docs inspected.
- [x] Verify eligible capture and offline replay with ordinary fixtures | Evidence: focused engine/store/CLI-package run exited zero; same bundle matched in a fresh process; effect, fork and invalid inputs were refused.
- [x] Record results and acceptance limits | Evidence: six qualifying real arms, two per state, passed the receipt audit with zero failed or unsettled commands. Results are in experiments/issue-427/README.md.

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

The coordinator opened draft PR #2100. Next, reserve a nonoverlapping quiet benchmark window, verify the available fixture and runner capabilities, and record aggregate measurements without committing the bundles.

The #269 worker verified that its Mac mini October checkpoint has no matching sound catalog in its sandbox or runner workspaces. The Linux guest has no host mounts. The staged Mac run therefore uses only public VM test binaries in `/Users/q/barn427-vm.lyntuyxo` after #269 releases the host. Both Darwin arm64 binaries were built successfully from the branch and its parent. The fixture-based run uses the already-verified December checkpoint and November catalog on Empiricist. It is waiting in `/root/.local/state/barn/issue-427-quiet.VZSEudkK` for the #425 controller to finish, load below 8, no active CI workers, and quiet Windows CPU. Each attempt has its own private output.

The strict value test identified that tree-order map serialization changed the native insertion identity. The encoder now records insertion order using the existing map API. Round-trip and malformed-input tests passed, including binary text, negative zero, nested map and rejection of an anonymous value. Rebuilt the candidate VM and Linux binaries. The original real controller had no started arm and was replaced with a fresh evidence directory `/root/.local/state/barn/issue-427-quiet.C1G2iqst`; the old admission receipts were preserved.

The six Mac VM arms completed with exit 0, 22 samples per arm, and peak one-minute loads 1.90–2.55. Capture-off time ranged from −3.23% to +5.26% versus baseline. The ambient-heavy tostr workload rose from 29.69 ms and 14.14 MB per operation off to 52.27 ms and 92.46 MB on. The experiment contains every aggregate. The Mac was released. PR #2100's Elle workflow was still queued, so it had no manifests to retain yet.

## Master integration

The only direct conflict was in `txnMeta`. The merge preserves both replay
read capture and the landed value-size cache. The renewal field test records
that a renewed transaction begins without a collector; the capture decision
rejects a renewed attempt. The build job had reported unchecked temporary
file cleanup and a redundant embedded-value selector. Cleanup now reports
unexpected removal failures, and the selector is simplified. Focused lint
reported `0 issues.`

The ordinary foreground fixture also exercises a configured `bf_abs`
wrapper. Before the fix its original capture returned 17 through the
wrapper, but playback omitted the protected flag and failed with `different
ambient builtin call 4 (tostr)`. Capture now verifies the original option
and protection publications are unchanged and persists both in the bundle.
Offline initialization restores both. The focused replay and store tests
passed with the new fixture and additional refusal cases for native stops,
changed options, WAIF reads, anonymous reads and identity-bearing ambient
arguments. This change only takes effect in capture and offline replay.

Managed capture-off Barn on the integrated source reported `68 passed, 2
deselected`, including capability admission. Pinned Elle seed 412 accepted
both healthy models and rejected property-read, relationship-read,
verb-memo and hot-memo controls. The healthy manifest recorded 812
parallel, 860 exclusive gates, five hot renewals and 359 verb memo hits.
A matching standalone `barn -replay` invocation from an empty directory
printed `replay matched`. The raw checker output is under
`.tmp/issue-427-integrated-elle`; the managed receipt is
`/tmp/barn-427-integrated-barn.xml`.

The serialized queue runs one matched #427 series with the integrated
candidate and landed control, after the two verified #425 arms and before
#269 and #266. The prior #427 waiter was retired before launching an arm.
Its admission, original binaries and fingerprints remain in the private
evidence directory. The corrected binaries match their staged fingerprints.
The #425 controller must be quiescent and its atomic pair receipt must
contain both qualifying arms before #427 starts. #425 recorded both valid
arms and exited. The first capture-off arm was excluded (`exit=0 loaded=1`)
after CI workers appeared. The controller then finished the full series,
and the audit exited zero on six `exit=0 loaded=0` arms with matching
roster, workload settings and command weights. Both player counts had
zero failed and unsettled commands in every accepted arm. The two on
arms recorded zero eligible bundles across 8,021 reportable exceptions.
The live workload therefore measures capture overhead but has no bundle
size sample. The ordinary standalone replay verified that an eligible
bundle matches in a fresh CLI process. The results and accepted cohort
denominators are in `experiments/issue-427/README.md`.

Master advanced again when the WAIF class memo landed. Its independent
renewal disposition and replay's disposition now coexist in the field test.
The WAIF memo starts fresh after renewal, and value sizing still carries
when the attempt holds WAIF images.

The post-measurement master merge combined the builtin registry's replay
classification and the native unary fast path. Only native `typeof` with
a pure, transactional signature uses the scalar path, and protected calls
still dispatch through their wrappers. The replay refusal test now reads
the same WAIF class property twice and confirms no bundle is written.
Focused engine, VM and store tests passed, including the fresh child CLI
fixture, range checkpoint charging, WAIF redefinition and renewal field
dispositions. Pinned Elle accepted both healthy models for seed 412 and
rejected the WAIF-read fault. Remaining local checker controls and the
redundant standalone Windows rebuild were stopped to avoid competing with
the timed Goodput run. Hosted checks will exercise the final merged source.
The throughput and capture metrics remain attributed to the measured pair.

## PR draft

**Title** Replay eligible failed foreground commands offline

**Body** Add opt-in capture of eligible failed foreground attempts with immutable pre-write images, an ordered ambient-call tape, and native traceback and tick evidence. Replay one ordinary VM slice in a private reconstructed store and fail closed on missing images or divergent ambient calls. Focused regression tests cover fresh-process replay, captured and missing absence, missing and differing builtin results, staged writes, forks, and excluded effects. Refs #427.
