<!-- codex-stop: 01a2afc3-ded2-7183-a288-95c79bf05411 -->
- [x] Check closure of #2617 | Evidence: GitHub returned closed true and state MERGED
- [x] Replace loop-specific reuse with a common bounded memo keyed by actual inputs | Evidence: vm/derived.go and builtins/memo.go, TestBuiltinReuseAcrossCallsAndBatches
- [x] Check reuse, changing arguments, invalidation and misses | Evidence: TestBuiltinMemoDispatch, TestBuiltinMemoLimits, TestBuiltinMemoLifetime and TestBuiltinMemoMissBackoff passed
- [ ] Push and open the replacement PR
- [ ] Merge when CI is green

# Goal
Replace the shortcut in #2617 with memoization based on actual reuse.

# State
Removed fixedArgs. The first four-entry execution cache improved cycling
listappend from 128.58 to 27.61 ms in bench_differ but slowed unique sin
from 61.22 to 103.38 ms. These are seven-run medians, not production timings.
Added per-builtin backoff. The final focused Go tests passed in vm and
builtins. The bench_differ selection used all original rows named by Pure
or explicitly memoized descriptors plus length_list, length_str and
loop_baseline. All 345 probes per engine parsed, with matching results.
Compared with the full baseline before #2617, 29 builtin rows crossed
on whole-loop medians, 23 starting more than 5% behind Toast. Equal went
from 0.94 to 1.02 times Toast. Fixed operands measure repeated calls only.

The 23 were acos, asin, cos, cosh, decode_binary, exp, listappend, listdelete,
listinsert, listset, log, log10, maphaskey, match, reverse, rmatch, setadd,
sin, slice, string_hash, string_hmac, strtr and tan.

Run python scripts/bench_differ.py --corpus experiments/builtin-memo/corpus.txt
--repeats 7 --out .tmp/varied for the nine result-consuming rows. All 63
probes per engine parsed and the results matched. The four-value listappend
cycle took 47.86 ms against Toast's 107.21 ms. Unique listappend took 609.77
against 95.85 ms. The timings varied substantially across runs.

# Decisions and why
Keep normal argument, protection, replay and quota checks. Cache successful
results only when their dependencies are known. Measure repeated and changing
inputs separately. Back off independently for each builtin after repeated misses.
Use Value.Identical for exact matches of independently constructed values.
Limit retained entries to four, each with at most four arguments and 16 KiB
of logical MOO values. Exclude finalizable values, replay, exceptions and
conflict retries. Keep cheap native operations and value_bytes on their
direct paths. The latter already has a collection size cache.

# Surprises
The previous PR is already merged. Its code needs replacement on master.

# Next step
Submit for CI, check the alternating warm and cold measurements, and merge
through the queue after green checks.
