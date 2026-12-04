# Issue 1245

## Goal

Measure and reduce repeated work in ASCII equality and list membership while preserving existing equality semantics.

## State

Merged #1278 delivers a dedicated ASCII equality routine and removes repeated mixed-type checks from strings in both `in` and `is_member`. Its PR records exact value matches and 2.01× Toast timing for string membership, against the issue's ≤1.3× target. Current master still dispatches and extracts the same string needle for every case-insensitive candidate. Check exact current timing before specializing that path. Case-sensitive `is_member` already hoists the string needle.

Current-baseline medians were 6.80, 14.81, 11.96 and 10.82 ns for the four issue comparisons, all zero allocations. Folded `in` and `is_member` took 34.46 and 35.07 ms over the 500-string list with 5,000 queries. The unchanged exact-string and integer controls took 12.22 and 5.54 ms.

## Decisions

Share one typed search between the VM's list `in` and `is_member`. Read the needle once and call the existing equality routine directly for each string candidate. The exact branch still compares raw strings. Keep existing dispatch for booleans, numbers and other types.

An eight-byte comparator experiment made direct comparisons slower and was removed. The first membership candidate regressed exact-string and integer controls. The final typed search uses a shared exact path, keeps integer dispatch ahead of the string branch, and lives alongside existing string comparisons. On this build the linker placed equalStrings at the same address as the baseline.

## Verification

Sixteen alternating Windows baseline and final samples: folded `in` 34.17 to 27.04 ms, folded `is_member` 34.79 to 27.98 ms, exact `is_member` control 12.15 to 11.81 ms, integer `in` control 5.434 to 5.279 ms. All four allocation counts and bytes were unchanged. Final direct comparisons measured 6.673, 14.44, 11.62 and 10.73 ns, all allocation-free. No repeatable loss versus the baseline in the direct comparisons. The three slower cases remain above the requested 10 ns.

The new type and compiled MOO tests passed ten race-enabled repetitions (`ok github.com/MongooseMoo/barn/types 2.147s` and `ok github.com/MongooseMoo/barn/vm 2.048s`). They cover same/mixed-case, distinct lengths, Unicode folding, raw bytes, escaped controls, first matching index, default case-sensitive matching and mixed list element types. Exact sources and statistics are under `G:/barn-sol-campaign/evidence/1245`.

## Next step

Publish with Refs #1245 and track exact-head checks. The ≤1.3× Toast timing gate remains open. Installed Debian WSL failed with `execvpe(/usr/bin/stat) failed: I/O error` before a new oracle run could start.
