<!-- codex-stop: 01a2626f-104e-7011-9041-8076ffea49f4 -->
- [x] Dispatch five Sol workers across available slots. | Evidence: checkpoint_export, conformance_coverage, memory_replay_status, shutdown_finalization and object_owner_validation received issue assignments.
- [ ] Resolve open Barn issues and verify their acceptance criteria.
- [ ] Publish and merge all campaign PRs via the repository queue.
- [ ] Verify zero open Barn issues and all campaign PRs merged.

## Goal

Deliver the approved priority-ordered campaign for all open Barn issues.

## State

The campaign started with 147 open issues. At 04:14 Mountain on December 11, GitHub reported 84 open issues. The 54 merged campaign PRs closed 57 issues. Six more issues closed after their fixes were verified on master. #2069 merged with two parents and closed #1870. #2036 became the queue head and #2114 entered at position 48.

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

## Decisions and why

Five Sol workers handled the issues across three available worker slots. Each PR targets master independently. A queued PR remains open until GitHub confirms the merge. The queue runs one merge group at a time. Its seven required checks cover unit tests, MOO conformance, isolation and checkpoint behavior.

The #2048, #2060 and #2083 changes overlap in WAIF property handling. Their combined test branch passed the focused race tests, both 16-case managed runs, and six isolation checker verdicts with zero checker errors. Integrate #2060 and #2083 independently when #2048 merges. The #1236 allocation and map-write gates pass. The latest matched class-read workload took 49.31 ms on Barn and 26.16–27.26 ms on Toast.

The #1295 range changes improved the million-write benchmark by 2.81–2.95 times. A 1,000-element interior replacement still allocates 24,624 bytes. A separate experiment reduced write allocations but slowed indexing and contiguous iteration. The production branch retains the flat list representation.

#2096, #2100, #2101 and #2108 record the workloads for #425, #427, #269 and #266. These issues remain open for comparable gameplay measurement. The controlled checkpoint experiment verified 24 reloads and 98–1,121 writer commits per checkpoint. #278 follows the seven predecessors in the original performance plan. Of those, only #275 remains open, with #2092 queued.

#2090 preserves immediate TLS rotation. #2095 bounds outbound connection waits, and #2099 supports direct cancellation. Transactional interruption while an earlier operation owns the commit gate remains open. #2085 preserves the worker error-map behavior observed on the pinned oracle. The SQLite build limit in #986, the WASM restore in #1436, and the cross-engine continuation in #981 depend on companion changes.

## Surprises

#2010 was outside the queue when pushed. It entered after its new checks passed, merged, and closed #1956. #2047 returned to the queue after integrating #2037. #2061 fixed a relationship negative control that previously failed to establish the intended setup. #2067, #2083 and #2112 incorporated it.

A normal cancellation request sometimes leaves a superseded workflow queued on its summary jobs. The conformance aggregate also publishes artifacts. Two obsolete CI runs lacked aggregates with surviving shards. The standard merger recovered one full report of 14,762 cases and one partial report of 11,827 cases. #2126 protects artifact-producing jobs and limits force cancellation to verified read-only summaries on a still-superseded attempt.

One #2055 merge-group run timed out waiting for a child to exit. The same selection later passed on that merge group and its parent, 16 cases apiece. A subsequent PR run passed a server argument to Bash and failed during startup. The repaired launcher passed six tests and its managed selection passed 15 cases. #2125 separately saw an unrelated package feed return HTTP 403. #2103 addresses that shared setup.

## Next step

- Follow #2036 and each subsequent merge group. Verify the merge has two parents and check every linked issue’s state. #2067 entered at position 49. For #2125 the failed package-install job was retried after the workflow completed. GitHub confirmed attempt 2 queued.
- Follow #2126 through checks and merge. Three workflows completed between queue inspection and normal cancellation, which reported HTTP 409. GitHub confirmed two successes and one cancellation. The script now rechecks such responses and counts confirmed completions separately. All 18 mocked tests passed.
- Integrate #2062 after #2023, #2115 after #2053, and #2124 after #2076. The flush-command allocation repair in #2115 passed five race-enabled repetitions.
- Verify #265 after #2084, #461 after #2081, #1842 after #2042, #1884 after #2118, and #1676 after #2109 and #2110. Those PRs reference their issues without a closing keyword.
- After #2122 merges, verify and close #909, #1094, #1603 and #1662. Twelve historical receipts contain 27 traceback comparisons. Current Barn retained line 11 through two saves. #1119 remains a separate compatibility question.
- Keep #761 and #765 open. The retained kernel record identifies one later database job that reached a shared memory limit. The first reported failures have no established cause. #2105 documents a separate memory-limit kill under #799.
- #2112 documents 237 shared builtin descriptors. #2119 and #2120 record cross-engine checkpoint evidence. #2121 checks the conformance execution ledger for #1112. #2125 records the distinct operand diagnostics in #1042 and #1680. #2127 records the nightly comparison behind already-closed #1033.
- #2087 still has a task-runtime integration conflict. #988, #1003, #1023, #1044, #1060, #1080, #1887 and #1950 remain open. #280 reserves local cleanup to the operator.
