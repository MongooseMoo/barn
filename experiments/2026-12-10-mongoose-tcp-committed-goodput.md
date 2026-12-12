# Mongoose TCP committed goodput

[Barn #265](https://github.com/MongooseMoo/barn/issues/265) measures successfully completed foreground commands at 1 and 16 players on the pinned Mongoose Toast executable and Barn. The workload sends native TCP input with weights of 35 look, 30 say, 10 inventory, 10 @who and 15 home.

## Reproduce

Build Barn with `go build -o .tmp/issue-265/barn.exe ./cmd/barn` and build the WSL observer as described in [workload diagnostics](../docs/workload-diagnostics.md#tcp-player-command-harness). With the two archives in place and TCP port 7777 free, run from PowerShell:

```powershell
uv run --frozen --project C:/Users/Q/src/lambdamoo-db-py python scripts/bench_players.py --engine both --players 1,16 --db C:/Users/Q/projects/mongoose/db/mongoose.db.new.2026-10-13T0505 --sound C:/Users/Q/projects/mongoose/db/sound.sqlite.barn395396-20261011T0348 --barn-exe .tmp/issue-265/barn.exe --toast-outcome-observer /tmp/toast-outcomes --out .tmp/issue-265/reproduce --keep-db
```

The recorded runs provisioned one shared copy through the same offline bootstrap and supplied its temporary login to both engines via `MONGOOSE_LOGIN_SCRIPT`. The bootstrap receipt preserved all 49 queued and 5 suspended tasks. Each engine received a byte-identical copy of that prepared checkpoint and of the catalog. The command above can generate independent temporary accounts from the same original archive. Its schedule guard checks each preparation. Use a fresh output directory and remove the observer argument for a terminal-only control.

| Input | SHA-256 |
| --- | --- |
| October 13 0505 Mongoose archive | `8893bfcd765736f0b5ae8198ddd950b15cd659d5c15d0481b9482c165f5cc4e8` |
| Prepared shared checkpoint | `1a434e540c3b882d105600d08ff758e6f4e1a103e21906162fcf9223954067ba` |
| October 11 0348 sound catalog | `ba15182e25c60e9795c10f8f9479095ff4d22ea9bf2a03d7d061446cfca241e4` |
| Pinned Mongoose Toast, Linux x86-64 | `a748a93644fe2b973cc85dfed902454a0a56c8b368afdc8104161ec76154d098` |
| Barn, Windows x86-64 | `3161cb747c00be02f6cbbb72991dedb9b15fadbf53e68babf019a44c66bafe15` |

Both engines used the roster `#2 #36 #71 #83 #100 #106 #116 #133 #180 #249 #261 #319 #330 #527 #541 #693`, with its first entry at one player. Each level settled for 60 seconds, warmed for 2 seconds and submitted commands for 8 seconds. Elapsed time includes drain through the last acknowledgement. The engine runs were sequential on one host. Toast used Debian WSL TCP and Barn used Windows loopback TCP. Other WSL processes were active during the run.

## Observed pair

| Engine | Players | Acknowledged | Committed | Aborted | Unknown | Elapsed (s) | Committed/s | p50 (ms) | p99 (ms) |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Toast | 1 | 19 | 18 | 1 | 0 | 9.145 | 2.0 | 521.21 | 2249.85 |
| Toast | 16 | 48 | 48 | 0 | 0 | 8.083 | 5.9 | 116.48 | 8062.88 |
| Barn | 1 | 305 | 305 | 0 | 0 | 8.004 | 38.1 | 17.12 | 491.99 |
| Barn | 16 | 773 | 771 | 2 | 0 | 8.622 | 89.4 | 45.32 | 1948.33 |

The observed pair returned `valid=true`, `inputs_match=true` and `committed_goodput_valid=true`. Both engines recorded zero transport failures and zero broken connections. Toast's observer finished with `incomplete 0`. The p50 and p99 use successful commands' TCP latencies and include the completion probe's round trip and scheduler delay. Toast's p99 in each cohort is the maximum measured latency because each cohort contains fewer than 100 successes.

## Terminal-only control

The control reloaded the same prepared checkpoint and catalog in both engines. It disabled the Toast observer and Barn runtime diagnostics, keeping the same command mix, levels, roster, settle time, seeds and completion probe.

| Engine | Players | Acknowledged | Elapsed (s) | Terminal/s | p50 (ms) | p99 (ms) |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Toast | 1 | 33 | 8.051 | 4.1 | 13.88 | 1804.08 |
| Toast | 16 | 42 | 10.240 | 4.1 | 240.13 | 10236.62 |
| Barn | 1 | 113 | 8.007 | 14.1 | 21.42 | 1574.14 |
| Barn | 16 | 662 | 8.183 | 80.9 | 57.95 | 2592.52 |

The control returned `valid=true`, `inputs_match=true` and `committed_goodput_valid=false`. Its measured inputs and settings matched the observed pair, and it completed with zero transport failures or broken connections. These acknowledgement counts include commands that may have aborted. Each engine ran once per condition. The difference between these sequential windows combines instrumentation cost with workload and host variation.

## Retained evidence

The comparison JSON, per-engine reports, per-command task IDs and latencies, full outcome stream, structured Barn logs, and bootstrap receipt are under `.tmp/issue-265/oct13-20261211T060541Z`. Earlier attempts against October 10 and December 6 checkpoints are preserved in `.tmp/issue-265/matched-20261010` and `.tmp/issue-265/matched-20261206`. Both attempts failed fixture preparation before playback with `offline bootstrap changed saved task scheduling` and retained the original copies and the rejected preparation output. Neither produced a measured cohort.
