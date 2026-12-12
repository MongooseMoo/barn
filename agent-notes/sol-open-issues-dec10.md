<!-- codex-stop: 01a2626f-104e-7011-9041-8076ffea49f4 -->
- [x] Dispatch five Sol workers across available slots. | Evidence: checkpoint_export, conformance_coverage, memory_replay_status, shutdown_finalization and object_owner_validation received issue assignments.
- [ ] Resolve open Barn issues and verify their acceptance criteria.
- [ ] Publish and merge all campaign PRs via the repository queue.
- [ ] Verify zero open Barn issues and all campaign PRs merged.

## Goal

Deliver the approved priority-ordered campaign for all open Barn issues.

## State

The campaign started with 147 open issues. GitHub opened #2129, #2132 and #2136 during the campaign, bringing the observed issue population to 150. Six issues closed after earlier fixes were verified on master.

Campaign totals: 126 verified two-parent PR merges. Of 150 observed issues, 117 are closed, including one as not planned. #2100 merged and #427 was closed after the tested head was verified on master. The eight accepted #269 checkpoint arms are complete and measured results have been pushed to #2101. At 16 players the worst overlapping command took 2.66 seconds with admission reopened and 5.19 seconds with admission held; all 16 checkpoints reloaded coherently. The #266 driver stopped after the first off arm due to external CPU activity and an incorrect classification of a background exception as a command failure. Preserve the failed measurement, fix this classification, and measure optional detail separately from the historical full typed-census baseline.

#2092 closed #275. #2090 improved TLS validation, while #1456 remains open because every handshake still reads both files. #2091 merged coverage for cancellation by one WASM waiter. #1436 remains open for interruptible guest restoration. #2088 merged the SQLite comparison and Linux driver prototype. #986 remains open for the driver change across supported platforms. #2084 merged the #265 matched real workload. #2079 closed #1717. #2097 closed #1948. #2093 closed #396. #2075 closed #1928. #2098 closed #1663. #2073 passed its hosted validation after restoring the property walk scratch and adding its renewal disposition.

One of 83 #2129 comparisons matches its reported signature: verb_cache_stats supplied process-specific counts to encode_binary. Both engines passed the ordinary controls. The repair bot opened #2130, so no duplicate PR was opened. Its head checks passed and GitHub shows no queue entry. The local correction to the inaccurate cache descriptions is awaiting authorization to update that PR.

### Verified deliveries

| Issue | PR | Verified state |
| --- | --- | --- |
| #1997 | #2003 | Merged, issue closed |
| #1855 | #2004 | Merged, issue closed |
| #1856 | #2005 | Merged, issue closed |
| #1851 | #2006 | Merged, issue closed |
| #1706 | #2008 | Merged, issue closed |
| #1854 | #2009 | Merged, issue closed |
| #1415 | #2011 | Merged, issue closed |
| #1957 | #2013 | Merged, issue closed |
| #1413 | #2007 | Merged, issue closed |
| #1846 | #2015 | Merged, issue closed |
| #1956 | #2010 | Merged, issue closed |
| #1705 | #2018 | Merged, issue closed |
| #1743 | #2022 | Merged, issue closed |
| #1746 | #2012 | Merged, issue closed |
| #1400 | #2014 | Merged, issue closed |
| #1958 | #2019 | Merged, issue closed |
| #1864 | #2020 | Merged, issue closed |
| #1881 | #2016 | Merged, issue closed |
| #1707 | #2025 | Merged, issue closed |
| #1943 | #2026 | Merged, issue closed |
| #1850 | #2030 | Merged, issue closed |
| #1921, #1736 | #2028 | Merged, both issues closed |
| #1848 | #2027 | Merged, issue closed |
| #1942 | #2024 | Merged, issue closed |
| #1862 | #2029 | Merged, issue closed |
| #1033 | #1036, #1087, #1770 | Previously merged, verified nightly world comparison and closed |
| #208 | #1889 | Previously merged, verified operator metrics and closed |
| #267 | #545, #1387 | Previously merged, verified 16-player allocation share, store race and conformance; evidence in #2078 |
| #1998, #2000, #2001 | #2002 | Previously merged, matched each recorded post-fix result and closed |
| #1697, #1847, #1925, #1962 | #2031, #2017, #2035, #2032 respectively | Merged, issues closed |
| #1849, #1852 | #2033 | Merged, both closed |
| #1970 | #2038 | Merged, issue closed |
| #1913, #1939 | #2039 | Merged, both closed |
| #1886 | #2041 | Merged, issue closed |
| #1447, #1747 | #2043 | Merged, both closed |
| #1863, #1924, #1949, #1877, #1860, #1838 | #2040, #2037, #2046, #2049, #2051, #2050 respectively | Merged, issues closed |
| #1960, #1927 | #2034 | Merged, both closed |
| #1884 | #2057 | Merged first portion; full verified closure follows #2118 |
| #1858 | #2052 | Merged, issue closed |
| Elle negative-control repair | #2061 | Merged before #2021 |
| #1410, #1923 | #2021 | Merged, both closed |
| #1965 | #2063 | Merged, issue closed |
| #1890 | #2064 | Merged, issue closed |
| #1876 | #2068 | Merged, issue closed |
| #1878 | #2065 | Merged, issue closed |
| #1844 | #2066 | Merged, issue closed |
| #1966 | #2059 | Merged, issue closed |
| #1869 | #2058 | Merged, issue closed |
| Queue cancellation reporting | #2071 | Merged |
| #1870 | #2069 | Merged, issue closed |
| #1882, #1883 | #2036 | Merged, both issues closed |
| #1866, #1740, #1720, #1885 | #2072, #2077, #2076, #2054 respectively | Merged, issues closed |
| #1842 | #2042 | Merged and issue closed after checking the ten-probe benchmark and isolation results |
| #1865, #1840 | #2045, #2056 respectively | Merged, issues closed |
| #1920 | #2082 | Merged, issue closed |
| #267 profile | #2078 | Merged after the issue was closed |
| #1916 | #2086 | Merged, issue closed |
| #1845 | #2070 | Merged, issue closed |
| #1295 | #2080 | Merged literal allocation and error improvements; large interior writes remain open |
| #461 | #2081 | Merged and issue closed after verifying workload and isolation results |

## Decisions and why

Five Sol workers handled the issues across three available worker slots. Each PR targets master independently. A queued PR remains open until GitHub confirms the merge. The active master rule configures one entry to build and one to merge, selects the MERGE method, and allows 30 minutes for merge-group checks. Seven required checks cover unit tests, MOO conformance, isolation and checkpoint behavior. The queue script found no superseded runs at 06:26; two #2070 jobs were waiting for a runner.

The #2048, #2060 and #2083 changes overlap in WAIF property handling. Land #2048, then integrate #2060 against live master. The verified #1236 optimization uses #2060's class-definition identity and invalidation hooks. Integrate it on #2083 once both predecessors land. The detached candidate reduced the original read median from 50.71 to 25.22 ms, against Toast at 27.06–28.96 ms. Alternating instances improved from 48.01 to 26.40 ms within a class and 48.74 to 43.31 ms across classes. The local control moved from 8.07 to 8.17 ms. Values matched, allocation counts were unchanged, and seven pinned isolation verdicts matched expectations with zero checker errors. Verify those gates on the published integration before closing #1236.

The #1295 range changes improved the million-write benchmark by 2.81–2.95 times. A 1,000-element interior replacement still allocates 24,624 bytes. Both original loops overwrite published elements. The append frontier only authorizes new positions, and retry snapshots and fork frames may retain the earlier list. The production branch retains the flat list representation. Two detached variants kept sharing metadata off ordinary lists. The best preserved a 48-byte flat payload and reduced an interior write to 64 bytes and one allocation. Ordinary indexing still took 2.56–2.58 microseconds per thousand reads against 1.46–1.81. Immediate contiguous reads erased the write saving. Both engines matched all 30 outputs in each of four comparisons. Alias, size, finalizer and checkpoint tests passed. Neither variant was promoted. The detached comparison worktree is preserved at .tmp/sol-dec11-1295-flat-tag under the campaign checkout.

#2096, #2100, #2101 and #2108 record the workloads for #425, #427, #269 and #266. Two #425 measurements started on an idle host. CI workers appeared during 20 of 28 samples in the first run and 18 of 27 in the second. Both samples were rejected and the controllers continue waiting. The controlled checkpoint experiment verified 24 reloads and 98–1,121 writer commits per checkpoint. At 07:30 Mountain, #2092 merged with two parents and closed #275. This was the final pending prerequisite for #278. GitHub reported 70 open issues and 45 queue entries, with #2073 leading.

#2090 preserves immediate TLS rotation. #2095 bounds outbound connection waits, and #2099 supports direct cancellation. Transactional interruption while an earlier operation owns the commit gate remains open. For #1458, a lane-local read candidate preserved priority ordering and passed three race repetitions but had time ratios of 1.0244 and 1.0272 against baseline at one and eight CPUs. It remains experimental. #2085 preserves the worker error-map behavior observed on the pinned oracle. The SQLite build limit in #986, the WASM restore in #1436, and the cross-engine continuation in #981 depend on companion changes.

## Surprises

The #2116 shard had 194 direct and 1,450 capability-probe timeouts. Its first traceback came from the login command. Two numbered receiver paths supplied Go's zero Value, which denotes MOO integer zero, for an absent alternate receiver. Both paths now initialize it to None. The ordinary login regression failed before the change and passed five race-enabled repetitions afterward. On the pushed repair the same hosted shard passed 2,910 cases with 25 skips and two deselections in 144.29 seconds.

#2010 was outside the queue when pushed. It entered after its new checks passed, merged, and closed #1956. #2047 returned to the queue after integrating #2037. #2061 fixed a relationship negative control that previously failed to establish the intended setup. #2067, #2083 and #2112 incorporated it.

A normal cancellation request sometimes leaves a superseded workflow queued on its summary jobs. The conformance aggregate also publishes artifacts. Two obsolete CI runs lacked aggregates with surviving shards. The standard merger recovered one full report of 14,762 cases and one partial report of 11,827 cases. #2126 protects artifact-producing jobs and limits force cancellation to verified read-only summaries on a still-superseded attempt.

One #2055 merge-group run timed out waiting for a child to exit. The same selection later passed on that merge group and its parent, 16 cases apiece. A subsequent PR run passed a server argument to Bash and failed during startup. The repaired launcher passed six tests and its managed selection passed 15 cases. The new head passed all seven required hosted checks and returned to the queue. #2125's HTTP 403 retry passed. The longest of 48 successful packaged comparison steps took 256 seconds. #2128's 20-minute step limit passed all seven required checks and entered the queue.

## Earlier findings and handoffs

#560 closed after #2117 merged. The pinned Toast run and Barn shard reports contain both max_line_bytes cases with zero errors, failures or skips. The Barn aggregate was cancelled. The receipts establish the individual case results. The proposal and landed bounds complete the research requested by #560.

Monitor #2114 and then #2067 through their merge-group checks. The #1915 oracle fixtures and the nested #2099 recovery checkout are preserved under the main checkout's .tmp. For #1295, an independently returned flat array of 1,000 values occupies at least 24,000 bytes. The remaining 16 KB target requires a different storage or publication contract. Existing VM and compiler tests passed. For #1458 the lane-local dequeue trial passed three race repetitions. Across twelve matched cohorts its eight-CPU logged-in median was 37,878 ns/op versus 37,958 on the queued PR, while the one-CPU pre-login path slowed from 1,666 to 1,725 ns/op. The queued heads retain their measured production changes. Both investigations are preserved under the main checkout's .tmp. All four quiet-workload controllers are running. During the latest #425 recorder-on arm the next controller observed eight concurrent workers, so check the accepted pair receipt before using those results.

Close #1880 after #2116 merges with two parents. The defensive assessment found both requested receiver classifications implemented. Ordinary numbered login and the existing inert classification cases cover the receiver contracts, with three focused race repetitions and all four hosted conformance shards passing. The evidence is preserved in the #1880 checkout under .tmp/1880-closure-assessment.md.

#2075 merged with two parents and #1928 closed. The recorded wide move and verb publication medians fell from 28.4 to 16.9 and 20.2 to 6.7 microseconds respectively.

#2098 merged with two parents and #1663 closed. #2095 has a local scheduling analysis committed beyond its admitted head. Preserve that commit when retiring the merged checkout. It covers four passing reverse-lookup boundary and shutdown tests. The bounded dial change references #1486. Completing the scheduler work requires a decision on committing a suspension between the MOO operations before and after the dial.

#2131 passed all seven required hosted checks and entered the queue at position 41. Its description references #278. Close the issue once the final change and the benchmark evidence land on master.

#265 is closed as completed. Its merged experiment includes the replay command, the shared fixture identity and goodput, p50 and p99 for both player counts on each engine. Barn recorded 38.1 and 89.4 committed commands/s, and Toast recorded 2.0 and 5.9. All four cohorts had zero unknown outcomes.

The #2073 integration restored the property walk scratch used on master. Both Linux builds, six managed cases on each engine, the focused race tests and 38 Elle checks passed. The next hosted test identified the missing renewal inventory entry. The pushed correction verifies scratch reuse within one transaction and fresh scratch after renewal. The full store suite and eight pinned Elle checks passed locally. All seven required hosted checks passed and GitHub requeued #2073 at position 42. The detached integration checkout is preserved under the campaign checkout in .tmp/sol-dec10-275-with-2073. Keep collecting #425 measurements: the 267 commands/s run recorded five to six concurrent CI workers.

#2131 includes scalar addition and bounded list reads in integer ranges, avoids a duplicate successful property lookup on a wizard snapshot, and recognizes the registered native typeof in ordinary builtin dispatch. The original rows all met the 1.2 times Toast target in two candidate arms. Property access was 1.19 and 1.18, list indexing 0.09, integer arithmetic 0.15–0.16, float arithmetic 0.16 and nested loops 0.14. The separate abs control took 31.86 and 31.58 ms versus 30.27 and 30.44 ms on the prior head. All 22 corrected holdouts completed in each of six interleaved arms. The string concatenation regression was traced to range recognition and fixed. The controlled object name comparison changed direction between arms. The managed selection passed 73 Barn cases, the three focused race suites passed, and pinned Elle accepted both healthy histories and rejected all three negative controls. The final evidence was pushed. Verify the two-parent merge before closing #278.

- #2074 now builds the anonymous hierarchy result with its original receiver and uses the numbered-list constructor for owned_objects. The production build and vet passed, managed Barn passed four cases, and the measured parent, child and location allocation counts were 2, 2 and 1. #2048 now charges the 24-byte node on the optimized literal path. The one-entry map raises E_QUOTA at 87 bytes and succeeds at 88. The pinned checker returned four verdicts with zero errors. Both repairs are pushed. #2125, #2123 and #2127 entered at positions 50, 51 and 52. #2110 still fails its conformance shard until #2109 lands the shared signature formatter.
- #2126 passed its required checks and entered the queue at position 53. Three workflows completed between queue inspection and normal cancellation, which reported HTTP 409. GitHub confirmed two successes and one cancellation. The script now rechecks such responses and counts confirmed completions separately. All 18 mocked tests passed. After #2077 merged, the repaired #2055 and #2074 returned to positions 53 and 54.
- #2062 now includes landed #2023. The active writer authorizes against its own property metadata. The focused race tests passed, the managed targets each passed three tests, and Elle completed seven checks with zero errors. All seven required hosted checks passed on the updated PR. GitHub admitted it at position 46 behind #2092.
- Integrate #2115 after #2053. #2053 left the queue when both managed engines exceeded the five-second wait after kill. The shared harness retained its process reference and allowed further connection attempts. The cause of the first shutdown delay remains unknown. No quiet benchmark ran during the failures. The refreshed options branch passed the managed cases on both engines, three focused race repetitions, and seven required checks before reentering at position 53. #2124 integrated #2076 and entered the queue. The four quiet-workload controllers restarted in order after the original processes disappeared. #427 now requires two accepted #425 results and its predecessor’s exit.
- Verify #265 after #2084, #461 after #2081, #1842 after #2042, #1884 after #2118, #1612 after #2109, and #1676 after #2109 and #2110. Those PRs reference their issues without a closing keyword. All 12 public records for #1612 were reconciled: eight report float formatting, two report builtin argument typing and two are administrative. The merged float fix and the tested #2109 candidate cover both discrepancies.
- After #2122 merges, verify and close #909, #1094, #1603 and #1662. Its final issue-by-issue table covers 12 historical receipts and 27 traceback comparisons. #909 includes both the old reset to line one and later positive shifts. #1094 shows shifts of nine and eighteen, #1603 repeats a five-line shift, and #1662 has the historical 11 to 13 shift reproduced on an ordinary case. Current Barn retains line 11. #1119 remains a separate compatibility question. Preserve the detached catalog comparison checkout nested in #1144 before retiring that checkout after #2112.
- Retain #1207 for the compound precedence and internal-value cases. All 21 archived reports reconciled: 37 observations represent four distinct members. Thirteen involve the invalid list key, eight the float property key, eight the recycled-object argument, and eight an internal value. The ordinary regressions cover the first three component errors; the compound program's earlier E_RANGE remains unaccounted for.
- Keep #761 and #765 open. The retained kernel record identifies one later database job that reached a shared memory limit. The first reported failures have no established cause. #2105 documents a separate memory-limit kill under #799 and entered the queue at position 52. The updated queue script confirmed all three superseded #2126 runs completed with cancellation.
- For #1144, all 60 printed catalog comparisons agreed on all 237 shared descriptors. The two archived reports retained all 47 member outcomes: 18 catalog, 25 containing SQLite results, and four other outputs. The map difference matches merged #1130 and its ordinary regression passed on both engines. The string difference came from one-argument crypt, which generates a random salt on each engine. Small SQL schema and recovery checks passed on both engines. The prior state behind three archived composite SQLite outcomes remains unknown. #2112 documents the catalog contract. #2119 and #2120 record cross-engine checkpoint evidence. #2121 checks the conformance execution ledger for #1112. #2125 records the distinct operand diagnostics in #1042 and #1680. #2127 records the nightly comparison behind already-closed #1033.
- #2087 still has a task-runtime integration conflict. #988, #1003, #1023, #1044, #1060, #1080, #1887 and #1950 remain open. For #280 the pattern-based root hygiene rule and reversible dry-run script are already on master. The disposable index tests rejected all 43 legacy names and two new names. The issue reserves local removal of scratch data to the operator.

## Remaining issue decisions and evidence

The following 31 issues are in addition to the replay, checkpoint and conflict-census measurements. Each has a specific outstanding requirement.

| Issues | Outstanding work |
| --- | --- |
| #1119, #1915 | Choose the required compatibility behavior for twice-restarted traceback lines and for curl worker errors. The pinned oracle and the existing Barn contract or issue description disagree. |
| #1295 | The two-allocation interior write uses 24,624 bytes for 1,000 values. The measured sharing variants traded faster writes for slower indexing or iteration. The approximate 16 KB target remains open. |
| #1352, #1486 | Interrupting inline curl or splitting a dial across a suspension changes which transaction can publish first. Direct cancellation and bounded wait changes have landed. |
| #1456 | A one-second TLS refresh interval delays detection of certificate rotation and unreadable credentials. Existing tests require both on the next handshake. |
| #416, #981, #986, #1436 | Completion needs companion work in the shared conformance harness, Toast, the SQLite generator/driver, and Wazy respectively. Publication requests are pending. |
| #2129, #280 | #2129 has a corrected local version of the bot branch; authorization to correct its existing PR is pending. #280 reserves actual removal to the operator. The dry run identified 170 files totaling 1,877,969,474 bytes. |
| #988, #1003, #1023, #1044, #1060, #1080, #1887, #1950, #1929 | Automatic approval review rejected the saved-stack, input-routing or task-runtime work for possible cybersecurity risk. PR #2087 still has an integration conflict. |
| #761, #765, #799 | Later worker-pressure and memory-limit evidence is preserved. It does not establish the cause of the originally reported failures. |
| #1042, #1680, #1099, #1139 | Merged diagnostics and compatibility records cover checkpoint reports. The original failures still lack verified end-to-end resolution. |
| #1144, #1207, #1661 | Three historical composite SQL outcomes lack prior database state; the compound precedence case is unverified; the elapsed-time changes leave synchronous matching or compilation work outstanding. |

## Next step

1. #2096 merged and #425 closed with the measured recorder-off/on comparison and recommendation on master. Permission to post the separate closing comment is pending.
2. #2100 merged and #427 closed. Six qualifying matched arms completed with no failed or unsettled commands. Capture-off median goodput stayed within the control ranges. Capture-on goodput fell 12.16% at one player and 10.42% at 16 players. No live bundle was written across 8,021 recorder outcomes. A separate 3,323-byte eligible fixture replayed successfully in the standalone CLI.
3. Publish the completed #269 comparison in #2101. The controller exited after eight quiet arms and one loaded exclusion. All 16 dumps reloaded coherent probe values. There were 15,947 committed commands, 26 aborted commands, and zero unknown outcomes or transport failures. At 16 players the worst overlapping command reached 2.66 seconds with admission reopened and 5.19 seconds with it held. The #266 controller picked up in the established order. Finish the six census arms and document the keys above the issue threshold and corresponding mechanisms.
4. For each result, verify the linked issue criteria, publish the substantive experiment with the task note, use the normal merge queue, verify its final commit on master and check the issue closure. Retain the prior comparison failures, remaining policy choices and companion-repository decisions.
5. Retain the landed queue handoff for #2133 and #2132, the archived runner timeouts for #2112, and #2135's relationship to #1458 and landed #1569. Verify issue links for #2074, #2060 and #2115 against #1843, #1959 and #1951 respectively.
