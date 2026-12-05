# Mongoose TCP terminal goodput on Barn and Toast

The benchmark uses the same real Mongoose workload on both engines to measure how TCP command throughput and latency change from 1 to 16 players. It follows [Barn #265](https://github.com/MongooseMoo/barn/issues/265).

## Reproduce

From the Barn checkout in PowerShell, build `go build -o .tmp/barn-265.exe ./cmd/barn` at revision `690a8129e78f43c6eb3841ab2baa5afb08964e05`. Use a current `lambdamoo-db-py` checkout with `Reader.read_v17_header`, Debian WSL with the Mongoose Toast build, and free port 7777. Keep both archived inputs fixed and use a fresh `--out` directory.

```powershell
uv run --frozen --project C:/Users/Q/src/lambdamoo-db-py python scripts/bench_players.py --engine both --players 1,16 --db C:/Users/Q/projects/mongoose/db/mongoose.db.new.2026-10-13T0505 --sound C:/Users/Q/projects/mongoose/db/sound.sqlite.barn395396-20261011T0348 --barn-exe .tmp/barn-265.exe --out .tmp/issue265-oct13
```

| Input | SHA-256 |
| --- | --- |
| Mongoose October 13 T0505 checkpoint | `8893bfcd765736f0b5ae8198ddd950b15cd659d5c15d0481b9482c165f5cc4e8` |
| October 11 T0348 Mongoose sound SQLite backup | `ba15182e25c60e9795c10f8f9479095ff4d22ea9bf2a03d7d061446cfca241e4` |
| Barn Windows/amd64 executable, Go 1.27.1 | `9a64b56580374ae59450b27cdf1d46cae088a819573be6ecd2a0a389fa4a1a55` |
| Pinned Toast executable, source `72e3c7f96ce7a41fdeba793aef8818dc4408072e` | `a748a93644fe2b973cc85dfed902454a0a56c8b368afdc8104161ec76154d098` |

The benchmark's Toast path `/root/src/toaststunt-mongoose-login-20260917/build-release/moo` matches the executable at the issue's pinned path `/root/src/toaststunt-mongoose/build-release/moo` byte for byte. The engines run sequentially on one host with Barn on Windows loopback and Toast on Debian WSL TCP. Each gets its own disposable checkpoint and catalog copies.

The archived catalog reports `PRAGMA quick_check = ok` and contains 229,142 `Sounds` rows and 123,338 `AssetFiles` rows. The checkpoint's `#2585` sound handler reads these tables and joins `AssetFiles` to `AudioContent` to look up duration. The existing snapshot repair reconnects its SQL handle and ensures the legacy `assets` table exists. Both copies passed the bootstrap guard with 49 queued and 5 suspended tasks preserved. Both `bootstrap-schedule.json` receipts have SHA-256 `1c5898e6ab37afc39f172d025aa3a50b8a1b7b4e771f701aa537388f06fe1d5d`.

The driver logs in each real roster player using a temporary account. It uses 60 seconds of settle time after each level's logins, a 2-second warm-up, and an 8-second command-submission window with the same per-player seeds. The command weights are look 35, say 30, inventory 10, `@who` 10, and home 15. Each connection sends its next command only after the preceding input task disappears and the terminal probe acknowledges it. Latencies include that round trip and any probe scheduling delay. Goodput divides measured completions by the elapsed time through the last acknowledgement, including drain. Detached background work is outside the measured input task.

The roster in both runs was `#2 #36 #71 #83 #100 #106 #116 #133 #180 #249 #261 #319 #330 #527 #541 #693`, with its first entry used for the one-player level.

## Results

| Engine | Players | Terminal acknowledgements | Elapsed (s) | Terminal goodput (commands/s) | p50 (ms) | p99 (ms) | Transport failures / broken |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Toast | 1 | 31 | 8.526 | 3.6 | 13.78 | 2,571.53 | 0 / 0 |
| Toast | 16 | 82 | 15.598 | 5.3 | 172.47 | 8,060.88 | 0 / 0 |
| Barn | 1 | 210 | 8.008 | 26.2 | 18.07 | 585.85 | 0 / 0 |
| Barn | 16 | 1,919 | 8.406 | 228.3 | 19.07 | 755.47 | 0 / 0 |

The driver exited `0` and wrote `comparison.json` with `"valid": true` and `"inputs_match": true`. It matched the source and initial copy hashes, sound hash, levels, command mix and roster. The driver generated a separate temporary account password for each prepared copy and recorded different prepared checkpoint hashes. Both catalog copies matched the source before launch. The reports and server logs are under `.tmp/issue265-oct13/{toast,barn}/`.

Mean `say` latency rose from 641 to 7,622 ms on Toast and from 36 to 160 ms on Barn. Toast drained for 7.598 seconds after the nominal 8-second submission window at 16 players. Its p99 at both levels is the largest measured observation because each cohort had fewer than 100 samples. This is one paired observation on one archive, with different operating systems and TCP paths. Use the numbers as an observed comparison on this setup.

## Command outcome evidence

`run_window` increments its success counter when `completed_command` receives the terminal acknowledgement. That acknowledgement indicates the input task is gone. The bracketed bodies had zero traceback lines, and the world's `#0:handle_uncaught_error` can suppress the player-visible traceback. The driver's `valid` result covers matched inputs and transport cohorts.

The Barn 16-player server log shows at least six measured input tasks with uncaught `E_NACC` from player `#71`'s `home` command. These are foreground input tasks (`forked=false`) logged before the level finished at 05:57:29 local time and within its 8.406-second measured interval.

| Local server timestamp | Task ID | Receiver | Verb | Error |
| --- | ---: | --- | --- | --- |
| 05:57:24.915 | 2119870012 | `#71` | `home` | `E_NACC` |
| 05:57:24.937 | 2119870263 | `#71` | `home` | `E_NACC` |
| 05:57:25.343 | 2119873524 | `#71` | `home` | `E_NACC` |
| 05:57:26.525 | 2119881147 | `#71` | `home` | `E_NACC` |
| 05:57:27.424 | 2119885225 | `#71` | `home` | `E_NACC` |
| 05:57:28.780 | 2119892538 | `#71` | `home` | `E_NACC` |

The Barn log also records `E_FLOAT` in `#16077:tissue_n2` background tasks and in foreground `home` tasks near cohort boundaries. The acknowledged terminal metrics above include native input failures. Measuring committed goodput requires a common command-outcome signal on both engines and remains open in #265.

### Probe check on both engines

The same executable hashes were also run against disposable copies of `engine/testdata/toast-command-environment.db`. The TCP client sent one ordinary input at a time using the benchmark's actual completion probe. Test verbs separately logged their task IDs and the temporary exception and timeout callbacks logged `task_id()`, `queue_info(player)["last_input_task_id"]`, and the reason. Both engines returned an acknowledgement with an empty command body in all seven scenarios.

| Scenario | Independent observation |
| --- | --- |
| Normal return | The foreground command ran, and neither error callback ran. |
| Error caught inside the command | The `except (E_NACC)` path returned, and neither error callback ran. |
| Uncaught error handled by the world | `handle_uncaught_error` logged `E_NACC` and returned `1`, suppressing client output. |
| Foreground yields while a fork returns | The child logged a distinct task ID before the foreground acknowledgement. |
| Foreground yields while a fork raises | The callback logged `E_NACC` while `last_input_task_id` pointed at the foreground task. |
| Foreground and fork exhaust ticks | Both invocations of `handle_task_timeout` logged `"ticks"` while `last_input_task_id` pointed at the same foreground task. |
| Fork kills the suspended foreground | The child logged after `kill_task(parent_id)`. Neither error callback ran and the foreground never reached its post-suspend marker. |

The Toast exception callback ran with the failed task ID. Barn used a separate callback task ID for both foreground and background errors, so the two IDs available inside that callback cannot attribute the failure to the foreground reliably across engines. The killed case also confirms that a zero-error observation is insufficient. The driver exposes `committed_goodput_valid: false` in its JSON reports while retaining terminal metrics and transport status.
