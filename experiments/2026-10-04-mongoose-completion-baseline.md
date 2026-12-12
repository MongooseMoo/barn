# Mongoose command completion baseline

The historical comparison used Windows/amd64, `GOMAXPROCS=32`, a 2 s warm-up, an 8 s measurement window and the 106,067,660-byte Mongoose fixture with SHA-256 `489ff8d14884392dcfba6cd88d407e53a2140c03d4f0cc4b1b19cf2afd8a031e`. The newer harness waited for terminal output acknowledgement in both builds. The old control used the harness from the issue head and two `CloseDone()` signals. The [baseline report in #396](https://github.com/MongooseMoo/barn/issues/396#issuecomment-5984226134) records the three runs in order for each build.

| Build | Run | 1p completed/s | 1p `say` mean, ms | 16p completed/s | 16p `say` mean, ms | 16p abort | 16p unsettled |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Earlier control | 1 | 4 | 806.62 | 2 | 8,970.93 | 14.56% | 9 |
| Earlier control | 2 | 4 | 829.31 | 3 | 9,362.25 | 24.71% | 12 |
| Earlier control | 3 | 5 | 688.28 | 3 | 9,591.86 | 27.03% | 10 |
| Issue head | 1 | 4 | 793.52 | 5 | 4,141.52 | 18.16% | 5 |
| Issue head | 2 | 7 | 467.94 | 15 | 2,919.39 | 9.12% | 1 |
| Issue head | 3 | 5 | 621.25 | 5 | 3,834.64 | 19.53% | 6 |

At one player the ratio of median reported goodput was 5/4 = 1.25. All six 16-player cohorts were incomplete. The [follow-up report](https://github.com/MongooseMoo/barn/issues/396#issuecomment-5985703190) records 48, 50, 50 completed commands/s at one player and 53, 51, 53 at 16 with three settled cohorts at both levels after the dispatch and SQLite cache changes in #398 and #403.

## Current Barn slice timings

A one-player diagnostic run used the exact historical checkpoint, the archived October 2 sound catalog and the current 256 MiB SQLite default. `BARN_MONGOOSE_ONLY=say`, GOGC 400, and runtime diagnostics were enabled. The run reported `submitted=116 completed=116 failed=0 unsettled_at_return=0`, mean `say` latency 69.05 ms and p99 138.16 ms. The phase log includes warm-up. All 144 `say` task IDs contributed four VM attempts and three external completions. The table reports mean milliseconds by event ordinal within each task.

| VM slice | VM attempt wall | Following threaded operation wall | Completion to next VM entry | Admission wait for next slice |
| ---: | ---: | ---: | ---: | ---: |
| 1 | 2.432 | 0.039 | 1.737 | 0.007 |
| 2 | 0.151 | 53.154 | 0.790 | 0.009 |
| 3 | 0.132 | 0.103 | 2.209 | 0.011 |
| 4 | 0.962 | — | — | — |

The second threaded operation dominated this replay. The resumed admission wait is included within completion-to-VM and the VM attempts measure wall time. The measured window separately reports 0.536 ms of aggregate input admission wait over 232 records. These timings describe current Barn on the historical fixture. The historical profile and dispatch/cache observations above establish how the earlier build behaved.

## Matched TCP run

The [October TCP comparison](2026-10-04-bench-players-toast-vs-barn.md) omitted the sound catalog. Its `say` timings exclude the deployed SQLite scan. A replay with the paired driver, the historical checkpoint and the October 2 sound catalog (`15a72ae4b7b0d7cfd8f18ed0577c7065d3ddd46896a93ee8040e45e77752f162`) stopped during control-account preparation before either server started. The original input and rejected output remain in the private evidence directory. The driver printed `offline bootstrap changed saved task scheduling` for both engines and wrote `comparison.json (valid=False)`. Three interrupted tasks (1098969028, 1267076210 and 1659723378) moved to suspended with start time 0 and native function ID 0 on Toast's emergency save. The [later replay](2026-12-10-mongoose-completion-gate.md) provisioned the Toast login in memory and measured `say` on the exact checkpoint and catalog.

The paired driver uses `/root/src/toaststunt-mongoose-login-20260917/build-release/moo` for preparation. Its `src/tasks.cc:2121` interrupted-task loader creates `TASK_SUSPENDED` at time zero with `E_INTRPT` and queues it. That conversion happens before the emergency session creates its login account and saves the prepared checkpoint. The driver's schedule comparison correctly rejects that output. A saved input with an independently provisioned benchmark login can enter the driver through `MONGOOSE_LOGIN_SCRIPT` and avoid emergency preparation.
