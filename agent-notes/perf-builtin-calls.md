<!-- codex-stop: 01a2afc3-ded2-7183-a288-95c79bf05411 -->
- [x] Measure the existing builtin corpus on master | Evidence: .tmp/before/results.json, 850/850 successful probes per engine
- [x] Measure fixed-input loops | Evidence: .tmp/selected-base and .tmp/selected-after compared amortized loop cost only
- [x] Push and open the PR | Evidence: #2617
- [x] Merge after green CI | Evidence: GitHub reports #2617 merged

Superseded by [execution-local memoization](perf-builtin-memo.md).
The figures below measure skipping calls with invariant operands. They
do not establish improvements to the builtin implementations.

# Goal
Use the existing comparison script to beat Toast on at least 20 more builtins.

# State
The focused VM and builtin tests passed. The full runs completed 850/850
probes per engine on both builds. The 72-row selection completed 360/360 on
each. Both runs use the same binaries, database and unchanged corpus rows.

# Decisions and why
Use the corpus and loop subtraction in experiments/2026-12-18-builtin-bench-vs-toast.
Compare the same inputs on both revisions and count distinct builtin names.
Reuse a successful result register only inside a batch, with unmodified
inputs, a stable implementation and unchanged published quota options.
Leave ambient observations such as random draws and store reads alone.

# Surprises
The shared checkout has additional local commits. The focused decode_binary
row still trails Toast and is excluded from the count.

Across 170 rows, Barn beat Toast on 72 before and 106 after by net cost,
74 before and 105 after by whole-loop median. Those totals include
composite workloads. The memory_usage median ratio moved from 0.94 to 1.03.

Some controls took longer. The full sort median rose from 5.36 to 7.57 ms
while its minimum fell from 5.09 to 4.91 ms. To check variance, I reran
sort, abs, encode_binary and loop_baseline on CPU 12 in Debian with the
same two binaries and nine repeats each in ABBA BAAB order (A is before).
The medians of the four Barn medians per build were 9.42 to 9.82 ms for
sort, 56.85 to 58.15 ms for abs(-i), and 60.16 to 69.11 ms for encode_binary.
The latter two still beat Toast in all four changed runs. The cause of
these timing differences is unresolved. None counts toward the wins below.

# Builtin comparison

Run on each revision in Windows PowerShell with WSL Debian and the default
Test.db and Toast release build. Use a different output directory per run.

```powershell
python scripts/bench_differ.py --corpus experiments/2026-12-18-builtin-bench-vs-toast/corpus.txt --repeats 5 --out .tmp/after
```

The four time columns give net ns per loop iteration for the full corpus.
Divide each minimum by the iteration count and subtract that engine's
minimum loop_baseline time per iteration. The ratio columns use the script's
whole-loop medians, Barn divided by Toast. The last two come from rerunning
a 72-row subset with the same binaries. A ratio below 1 favors Barn.

These 22 distinct builtins were over 5% slower in both baseline runs on
both measures and faster in both changed runs on both measures. Five more
crossed with smaller initial gaps. The table excludes those close starts.
These are repeated fixed-input loops. They measure the amortized cost of
the call in the VM. A changing argument still invokes the builtin each time.
The corpus often returns 1, so the VM tests separately compare actual values,
errors, ticks and preemption state with canonical execution.

| Builtin | Barn before | Toast before | Barn after | Toast after | Ratio before | Ratio after | Subset before | Subset after |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| acos | 77.3 | 65.5 | 6.5 | 67.7 | 1.11 | 0.28 | 1.13 | 0.29 |
| asin | 75.6 | 66.2 | 6.4 | 68.9 | 1.09 | 0.28 | 1.11 | 0.29 |
| caller_perms | 56.8 | 27.8 | 5.6 | 27.5 | 1.75 | 0.56 | 1.64 | 0.55 |
| cos | 75.1 | 63.8 | 6.2 | 64.2 | 1.08 | 0.28 | 1.15 | 0.30 |
| cosh | 80.2 | 64.2 | 6.2 | 65.9 | 1.19 | 0.29 | 1.21 | 0.30 |
| exp | 72.9 | 62.2 | 6.2 | 63.3 | 1.13 | 0.29 | 1.21 | 0.31 |
| listappend | 1299.2 | 730.5 | 15.6 | 725.1 | 1.63 | 0.05 | 2.15 | 0.05 |
| listdelete | 863.5 | 721.6 | 12.2 | 724.7 | 1.34 | 0.04 | 1.32 | 0.05 |
| listset | 864.5 | 792.5 | 13.0 | 802.0 | 1.28 | 0.04 | 1.20 | 0.04 |
| log | 67.6 | 61.8 | 6.3 | 61.8 | 1.12 | 0.30 | 1.12 | 0.31 |
| maphaskey | 215.4 | 181.7 | 8.3 | 176.7 | 1.19 | 0.13 | 1.11 | 0.13 |
| match | 842.4 | 617.8 | 14.1 | 619.3 | 1.39 | 0.05 | 1.26 | 0.05 |
| reverse | 1216.9 | 270.4 | 15.2 | 280.3 | 4.48 | 0.12 | 4.52 | 0.12 |
| server_version | 72.3 | 57.0 | 6.0 | 57.0 | 1.21 | 0.33 | 1.31 | 0.32 |
| setadd | 1478.8 | 1060.2 | 17.4 | 1066.9 | 1.25 | 0.03 | 1.54 | 0.03 |
| sin | 74.2 | 64.6 | 6.2 | 66.3 | 1.06 | 0.28 | 1.13 | 0.30 |
| string_hash | 243.0 | 193.9 | 7.7 | 203.1 | 1.25 | 0.12 | 1.34 | 0.12 |
| string_hmac | 554.2 | 494.5 | 10.9 | 494.2 | 1.12 | 0.05 | 1.17 | 0.06 |
| strtr | 479.5 | 371.4 | 10.2 | 375.7 | 1.30 | 0.07 | 1.18 | 0.07 |
| tan | 82.0 | 69.2 | 6.5 | 69.4 | 1.15 | 0.28 | 1.20 | 0.29 |
| task_id | 47.0 | 26.9 | 5.7 | 27.1 | 1.53 | 0.55 | 1.51 | 0.55 |
| task_perms | 44.6 | 27.4 | 5.8 | 26.9 | 1.48 | 0.55 | 1.46 | 0.55 |

# Next step
See the replacement task above.
