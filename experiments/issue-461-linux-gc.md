# Barn #461 Linux GC measurements

## Fixture and method

This experiment compares GC settings on the October 10 Mongoose player workload.

- Checkpoint `mongoose.db.new.2026-10-10T0548`, 165,578,514 bytes, SHA-256 `12286fda9b50bffa826186e518f1ba14781bedbbfae7eae35197e9d8ebfc0d56`.
- Real sound catalog, 304,771,072 bytes, SHA-256 `ba15182e25c60e9795c10f8f9479095ff4d22ea9bf2a03d7d061446cfca241e4`.
- Debian WSL Linux/amd64, Go 1.27.1. The frozen binary's SHA-256 is `833b11d915eccf09bb7c787fc0fbc9e5b29a7da4772e55839532152c841ea58e`. The binary and raw logs are retained privately under `/tmp/barn-461.sohhEW`.
- The baseline source is the [merge of #1763](https://github.com/MongooseMoo/barn/commit/cccc57b8ac020b798fbd6617ded9e578c08448d7).
- 16 players, default repair and command mix, 10 seconds warmup, 60 seconds measurement, in-process command harness, memory sampling enabled. Host load was 11.01, 8.72 and 10.03 before compilation.

Run in an isolated checkout on Linux with `BARN_MONGOOSE_DB` and `BARN_MONGOOSE_SOUND_DB` set to absolute paths. The harness reads the checkpoint and copies the catalog to its private sandbox. Both source hashes matched before and after the recorded runs.

```bash
set -euo pipefail
run=$(mktemp -d /tmp/barn-461.XXXXXX)
sha256sum "$BARN_MONGOOSE_DB" "$BARN_MONGOOSE_SOUND_DB"
go test -c -o "$run/engine.test" ./engine
sha256sum "$run/engine.test"
cd engine
export BARN_MONGOOSE_DB BARN_MONGOOSE_SOUND_DB
export BARN_MONGOOSE_BENCH=1 BARN_MONGOOSE_PLAYERS=16 BARN_MONGOOSE_WARMUP=10s
export BARN_MONGOOSE_MEASURE=60s BARN_MONGOOSE_MEMSTATS=1
unset BARN_RUNTIME_DIAGNOSTICS
for gc in 400 200 100; do
    if BARN_MONGOOSE_GOGC=$gc "$run/engine.test" -test.run '^TestMongooseRealWorkload$' -test.v -test.count=1 > "$run/gc-$gc.log" 2>&1; then
        echo "GOGC $gc passed"
    else
        echo "GOGC $gc failed ($?)"
    fi
done
sha256sum "$BARN_MONGOOSE_DB" "$BARN_MONGOOSE_SOUND_DB"
```

## Results

| GOGC | Submitted/completed | Failed/unsettled | Goodput | p99 | Held from OS median / max | Forced-GC RSS | GC CPU share | History entries after forced GC |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| 400 | 4,093/4,093 | 0/0 | 68/s | 1,302 ms | 2,595 / 2,705 MiB | 2,851 MiB | 6.3% | 27,359 |
| 200 | 3,783/3,783 | 0/0 | 63/s | 1,471 ms | 1,556 / 1,650 MiB | 1,819 MiB | 11.4% | 26,318 |
| 100 | 3,707/3,707 | 0/0 | 61/s | 1,532 ms | 1,082 / 1,164 MiB | 1,302 MiB | 20.7% | 26,314 |

All three logs end in `PASS` with `failed=0 unsettled_at_return=0`. GOGC 200 provides the previously missing complete cohort at that setting. The table describes a memory and GC CPU tradeoff on this workload. Use repetitions before changing the default or attributing the observed goodput differences to GC.

At GOGC 400, the harness went from `history_objects=2433 history_entries=2797 readers=0 floor_lag=0` after startup to `history_objects=27229 history_entries=27359 readers=0 floor_lag=0` after drain and forced GC. The other two final history samples also reported `readers=0 floor_lag=0`. The diagnostics sample these counters independently. See [#461](https://github.com/MongooseMoo/barn/issues/461) for the original retention observation.

## Numbered history retirement comparison

Repeat the harness command above using two separately built executables for the unchanged baseline and the retirement change. Keep the fixture, catalog, player count and repairs identical. Use GOGC 400, 5 seconds warmup and 30 seconds measurement. Run baseline, candidate, candidate, baseline in separate sequential processes and retain each log. The baseline reuses the frozen executable listed above. The candidate binary SHA-256 is `9042f893997dfd52e1b62b9c682ad2db15a7e3cadcfea7d6e31a19b2710abab5`. Candidate and comparison logs are retained privately under `/tmp/barn-461-reclaim.k3j7Xi`.

Use the `holders after the forced GC` line to compare the remaining numbered history and the `memory MiB after the window and a forced GC` line for live heap and RSS. Monitor `cohort submitted` for terminal completions and `players=16 goodput` for p99. Retain each aborted or incomplete cohort for diagnosis.

| Run | Submitted/completed | Failed/unsettled | Goodput | p99 | Forced-GC live heap / RSS | History entries after forced GC |
|---|---:|---:|---:|---:|---:|---:|
| Baseline 1 | 1,639/1,639 | 0/0 | 54/s | 2,398 ms | 460 / 2,690 MiB | 12,375 |
| Candidate 1 | 1,438/1,438 | 0/0 | 47/s | 5,710 ms | 453 / 2,474 MiB | 0 |
| Candidate 2 | 1,078/1,078 | 0/0 | 35/s | 5,617 ms | 448 / 2,596 MiB | 0 |
| Baseline 2 | 1,769/1,769 | 0/0 | 58/s | 1,548 ms | 491 / 2,689 MiB | 14,311 |

All four cohorts passed, and both input files kept their original hashes. The candidate drained numbered history to zero in both runs and ended with 93–216 MiB lower observed RSS. Candidate goodput was lower in both pairs, and candidate p99 was higher in both pairs. One-minute host load at launch was 6.31, 10.99, 6.19 and 32.51 in run order. The maximum exclusive gate hold by `#1007:s_run` for wasted work was 3.343 s in baseline 1 and 5.201 s and 4.957 s in the candidates. The run found the history reclamation and the latency difference, and leaves the cause of the latency difference open.

### CPU profile follow-up

The same frozen binaries ran sequentially with a 20-second measurement window and `BARN_MONGOOSE_CPUPROFILE` pointing to separate files. Candidate and baseline completed 1,075/1,075 and 1,110/1,110 commands, respectively, with zero failed or unsettled commands. Goodput was 53/s and 55/s. Candidate p99 was 4,670 ms and baseline p99 was 4,865 ms. In this pair, the maximum `#1007:s_run` exclusive hold for wasted work was 3.997 s on the candidate and 4.247 s on baseline.

The candidate profile contains 149.71 s of CPU samples and `go tool pprof -top -cum -focus='NumberedHistory|NumberedRetirements'` reported `Focus expression matched no samples`. `StoreTxn.release` accounts for 0.04 s cumulative on the candidate and 0.03 s of 144.71 s on baseline. The CPU profiles include runtime startup and drain and cannot measure time blocked on locks. The p99 direction reversed in the profiled pair. Reclamation is reproducible in the original comparison, while a causal command-latency effect remains unestablished. Raw profiles, cumulative tables and command logs are retained privately under `/tmp/barn-461-reclaim.k3j7Xi`.
