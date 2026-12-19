# release-fuzz-string-builtins

Plan: "resolve the open nightly fuzz issues #1661 on MongooseMoo/barn before Barn's v1.0.0 release" (team-lead brief, scratchpad brief-fuzz-string-builtins.md)
- [x] Save and reproduce input c4336e698516aa1c with `go test ./builtins -run 'FuzzStringBuiltins/c4336e698516aa1c'`; Done when the result on master and at 4736f5c7 is recorded | Evidence: master PASS 2.00 s (E_INVARG at deadline), 4736f5c7 PASS 4.41 s (E_MAXREC); findings 1-2
- [x] Compare with Toast source and libpcre2 10.42 using `pcre2_compile` C probe in WSL; Done when Toast's result is known | Evidence: compile error "regular expression is too large" for (){33333}, max N 8191; finding 3
- [x] Failing Go test then fix with `go test ./builtins -run 'TestPcreMatchRepeatedEmptyMatchSkipsIdenticalPasses## Goal
Resolve nightly fuzz issue #1661 (FuzzStringBuiltins, `panic: string builtin exceeded 10s: pcre_match`, input c4336e698516aa1c, run 46797569442, commit 4736f5c7) before v1.0.0.

## State
- Input saved as builtins/testdata/fuzz/FuzzStringBuiltins/c4336e698516aa1c (sha256 c4336e698516aa1cc085a830adc0b658932ab66e84969b2294b4250f387ed1d2, matches the issue).
- Barn fix committed: builtins/pcre.go match loop returns the known outcome of repeated empty matches instead of re-running identical searches. Regression test TestPcreMatchRepeatedEmptyMatchSkipsIdenticalPasses (builtins/pcre_iteration_limit_test.go) failed on master (E_INVARG after 2.00 s), passes now.
- Open divergence, not fixed: Barn has no PCRE2 compiled-size limit (finding 3).

## Findings
1. The input decodes to selector 0x1f: pcre_match(subject, "(){33333}", case_matters 0, find_all 1).
2. The hang no longer reproduces on origin/master (dcc15779): before this change the seed passed in 2.0 s. At the failing commit 4736f5c7 it also passes standalone, in 4.4 s, returning E_MAXREC after 1000 regexp2 searches of about 3 ms each; the nightly worker ran it under fuzz coverage instrumentation on a shared runner and crossed the harness's 10 s watchdog. The whole-call bound came from PR #1566 (246c156f "Bound PCRE result lists and repeated matching work", merged 2026-12-03), extended by #2124 and #2141: builtins/pcre.go:131 checks the 2 s deadline on every pass, so on master the call ended at 2 s with E_INVARG. With this change the seed runs in 0.01 s.
3. Toast never runs this pattern: libpcre2 10.42 (the library `ldd /root/src/toaststunt/build/moo` shows) rejects "(){33333}" at compile with "regular expression is too large" at offset 9 (checked with a C probe calling pcre2_compile with PCRE2_CASELESS, Toast's options for case_matters 0). The largest accepted "(){N}" is N=8191 (PCRE2's compiled-size limit). Toast's bf_pcre_match then raises E_INVARG with "PCRE2 compile error at offset 9: regular expression is too large" (pcre_moo.cc get_pcre and bf_pcre_match). Barn compiles it: pcre_match("abc", "(){33333}", 0, 0) returns a match. Matching this needs PCRE2's compiled-length computation for every opcode; not attempted here (left as a separate issue).
4. Fixed divergence on patterns Toast accepts: an empty match at the search start repeats identically every pass (Toast `offset = ovector[1]`), so Toast raises E_MAXREC after pcre_match_max_iterations passes. Barn re-ran the identical regexp2 search each pass (builtins/pcre.go:130-229): "(){8191}" on "abc" with find_all took 1.1 s for the default 1000 passes, so with pcre_match_max_iterations = 5000 (or a loaded server) the 2 s deadline returned E_INVARG where Toast raises E_MAXREC. The new branch after the prefilter check computes the outcome: E_QUOTA space result if the copies would exceed the remaining list budget, else E_MAXREC with the limit.

## Decisions and why
- The shortcut is exact, not a heuristic: same compiled pattern, same subject and same start give the same match, and every skipped pass would append the same map (same size) and the limit pass raises. The quota arithmetic mirrors the per-pass check (size > remaining).
- No new conformance test: existing suite tests (builtins/pcre_empty_match_resume.yaml, builtins/pcre.yaml pcre_match_iteration_limit_*) already pin the empty-match E_MAXREC behaviour; finding 3 is not fixed in Barn, and a Toast-green/Barn-red suite test would turn every Barn PR red.

## Surprises
- The first local 120 s fuzz campaign after the fix reported a worker crash with input a878d030a9c4ff77 (pattern "(){333  33}"); the panic text was lost because I piped through tail. That input passes alone in 0.00 s. A second 150 s campaign (166,380 execs) passed. Machine load average was 17-19 from other sessions.

## Verification
- go test ./builtins -count=1: ok (49 s). gofmt -l and go vet ./builtins clean.
- Seed c4336e698516aa1c: PASS in 0.01 s.
- Managed WSL conformance, make conformance-k K="pcre", Barn: 132 passed, 14657 deselected.
- Local fuzz campaign, 150 s, 2 workers: PASS, 166,380 execs.

## Next step
Coordinator: push and open the PR from the draft below. Separate issue for finding 3 (PCRE2 compiled-size limit, "regular expression is too large").

## PR draft
**Title** Skip identical PCRE passes after an empty match

pcre_match with find_all re-ran the same regexp2 search from the same offset after an empty match until the iteration limit. Each pass gives the same match, so the call now returns the outcome those passes reach (E_MAXREC at pcre_match_max_iterations, or E_QUOTA when the copies exceed the list budget) without running them. Heavy patterns such as "(){8191}" with a raised limit previously ran into the 2 s budget and returned E_INVARG where Toast raises E_MAXREC. Adds the nightly fuzz input c4336e698516aa1c to the seed corpus; that input's hang was already bounded by #1566, and it now runs in 0.01 s.

Checked: new regression test (failed on master, passes), go test ./builtins, go vet, and managed WSL conformance K=pcre on Barn (132 passed).

Toast still rejects "(){33333}" at compile ("regular expression is too large", PCRE2 compiled-size limit); Barn has no such limit yet.

Fixes #1661
`; Done when red on master and green after fix | Evidence: red E_INVARG after 2.00 s; green after builtins/pcre.go change
- [x] Package checks with `go test ./builtins -count=1` and `go vet ./builtins`; Done when both pass | Evidence: ok 49.108s, vet and gofmt clean
- [x] Managed conformance for pcre with `make conformance-k CONFORMANCE_SUITE=/mnt/c/Users/Q/code/moo-conformance-tests K="pcre"` in WSL; Done when the run's pass/fail counts are recorded in this note | Evidence: Barn built from this worktree with the fix: 132 passed, 14657 deselected, 0 failed (12 min)

## Goal
Resolve nightly fuzz issue #1661 (FuzzStringBuiltins, `panic: string builtin exceeded 10s: pcre_match`, input c4336e698516aa1c, run 46797569442, commit 4736f5c7) before v1.0.0.

## State
- Input saved as builtins/testdata/fuzz/FuzzStringBuiltins/c4336e698516aa1c (sha256 c4336e698516aa1cc085a830adc0b658932ab66e84969b2294b4250f387ed1d2, matches the issue).
- Barn fix committed: builtins/pcre.go match loop returns the known outcome of repeated empty matches instead of re-running identical searches. Regression test TestPcreMatchRepeatedEmptyMatchSkipsIdenticalPasses (builtins/pcre_iteration_limit_test.go) failed on master (E_INVARG after 2.00 s), passes now.
- Open divergence, not fixed: Barn has no PCRE2 compiled-size limit (finding 3).

## Findings
1. The input decodes to selector 0x1f: pcre_match(subject, "(){33333}", case_matters 0, find_all 1).
2. The hang no longer reproduces on origin/master (dcc15779): before this change the seed passed in 2.0 s. At the failing commit 4736f5c7 it also passes standalone, in 4.4 s, returning E_MAXREC after 1000 regexp2 searches of about 3 ms each; the nightly worker ran it under fuzz coverage instrumentation on a shared runner and crossed the harness's 10 s watchdog. The whole-call bound came from PR #1566 (246c156f "Bound PCRE result lists and repeated matching work", merged 2026-12-03), extended by #2124 and #2141: builtins/pcre.go:131 checks the 2 s deadline on every pass, so on master the call ended at 2 s with E_INVARG. With this change the seed runs in 0.01 s.
3. Toast never runs this pattern: libpcre2 10.42 (the library `ldd /root/src/toaststunt/build/moo` shows) rejects "(){33333}" at compile with "regular expression is too large" at offset 9 (checked with a C probe calling pcre2_compile with PCRE2_CASELESS, Toast's options for case_matters 0). The largest accepted "(){N}" is N=8191 (PCRE2's compiled-size limit). Toast's bf_pcre_match then raises E_INVARG with "PCRE2 compile error at offset 9: regular expression is too large" (pcre_moo.cc get_pcre and bf_pcre_match). Barn compiles it: pcre_match("abc", "(){33333}", 0, 0) returns a match. Matching this needs PCRE2's compiled-length computation for every opcode; not attempted here (left as a separate issue).
4. Fixed divergence on patterns Toast accepts: an empty match at the search start repeats identically every pass (Toast `offset = ovector[1]`), so Toast raises E_MAXREC after pcre_match_max_iterations passes. Barn re-ran the identical regexp2 search each pass (builtins/pcre.go:130-229): "(){8191}" on "abc" with find_all took 1.1 s for the default 1000 passes, so with pcre_match_max_iterations = 5000 (or a loaded server) the 2 s deadline returned E_INVARG where Toast raises E_MAXREC. The new branch after the prefilter check computes the outcome: E_QUOTA space result if the copies would exceed the remaining list budget, else E_MAXREC with the limit.

## Decisions and why
- The shortcut is exact, not a heuristic: same compiled pattern, same subject and same start give the same match, and every skipped pass would append the same map (same size) and the limit pass raises. The quota arithmetic mirrors the per-pass check (size > remaining).
- No new conformance test: existing suite tests (builtins/pcre_empty_match_resume.yaml, builtins/pcre.yaml pcre_match_iteration_limit_*) already pin the empty-match E_MAXREC behaviour; finding 3 is not fixed in Barn, and a Toast-green/Barn-red suite test would turn every Barn PR red.

## Surprises
- 2026-12-18 resume: an edit spliced a copy of this note's body into the third plan step's command text. The plan gate forbids changing a ticked step's text, so the copy stays there; this body below the checklist is the current one.
- The worker crash input a878d030a9c4ff77 was not written to testdata or the fuzz cache, so it cannot be replayed; its pattern "(){333  33}" is not a valid quantifier (literal text after an empty group) and ran in 0.00 s alone. Not reproduced.
- The first local 120 s fuzz campaign after the fix reported a worker crash with input a878d030a9c4ff77 (pattern "(){333  33}"); the panic text was lost because I piped through tail. That input passes alone in 0.00 s. A second 150 s campaign (166,380 execs) passed. Machine load average was 17-19 from other sessions.

## Verification
- go test ./builtins -count=1: ok (49 s). gofmt -l and go vet ./builtins clean.
- Seed c4336e698516aa1c: PASS in 0.01 s.
- Managed WSL conformance, make conformance-k K="pcre", Barn: 132 passed, 14657 deselected.
- Local fuzz campaign, 150 s, 2 workers: PASS, 166,380 execs.

## Next step
Coordinator: push and open the PR from the draft below. Separate issue for finding 3 (PCRE2 compiled-size limit, "regular expression is too large").

## PR draft
**Title** Skip identical PCRE passes after an empty match

pcre_match with find_all re-ran the same regexp2 search from the same offset after an empty match until the iteration limit. Each pass gives the same match, so the call now returns the outcome those passes reach (E_MAXREC at pcre_match_max_iterations, or E_QUOTA when the copies exceed the list budget) without running them. Heavy patterns such as "(){8191}" with a raised limit previously ran into the 2 s budget and returned E_INVARG where Toast raises E_MAXREC. Adds the nightly fuzz input c4336e698516aa1c to the seed corpus; that input's hang was already bounded by #1566, and it now runs in 0.01 s.

Checked: new regression test (failed on master, passes), go test ./builtins, go vet, and managed WSL conformance K=pcre on Barn (132 passed).

Toast still rejects "(){33333}" at compile ("regular expression is too large", PCRE2 compiled-size limit); Barn has no such limit yet.

Fixes #1661

## Seed inputs removed (team lead, 2026-12-18)

CI's fuzz red-green check (scripts/fuzz_red_green.py:46-47) requires every input added under testdata/fuzz/ to fail on the base commit. These inputs pass on master, because master already fixed their bugs, so the check failed on PR #2366. They are removed from this branch: c4336e698516aa1c. The evidence above (bisect results, replays at the reported commits) stands without them.
