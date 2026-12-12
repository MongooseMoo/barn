<!-- codex-stop: 01a2627b-688e-7ed1-932b-637e861e4800 -->
- [x] Trace terminal accounting on both engines and repair the existing harness | Evidence: native Toast return sequence 0, 1, 2 then 0 with incomplete 0; Barn TCP diagnostic results {7: committed, 8: aborted, 10: committed}; 24 focused tests passed.
- [x] Measure valid matched 1-player and 16-player TCP runs and preserve evidence | Evidence: both commands exited zero, observed comparison has committed_goodput_valid=true, control has terminal valid=true, and the experiment records all eight cohorts.

## Goal

Measure committed command goodput and p50/p99 over matched real Mongoose TCP cohorts.

## State

The existing TCP probe forks and polls `task_stack(last_input_task_id)` before sending a nonce. `run_window` currently counts that nonce as a successful completion. The disposable fixture can acknowledge a normal return, a handled abort or a killed task the same way.

## Decisions and why

Preserve native command dispatch. The exact outcome has to come from the native task boundary before its result and identity are lost. A MOO wrapper around the command changes the dispatch or call-stack behavior under measurement. Inspecting traceback text cannot recover handled aborts.

## Surprises

`scripts/bench_players.py` pins `/root/src/toaststunt-mongoose-login-20260917/build-release/moo`. Its checkout and `/root/src/toaststunt-mongoose` both show the same source revision. The pinned binary has no `finished_tasks` registration and `SAVE_FINISHED_TASKS` is disabled. Even the optional source implementation records `suspended` and per-run timing without a normal-versus-aborted terminal field. Toast's native `execute.cc` retains `OUTCOME_ABORTED` through an error hook that handles the error without printing a traceback. `tasks.cc` assigns the foreground ID and discards the outcome at the native boundary. Barn emits terminal task diagnostics, but the current symmetric probe never carries them to the verdict.

## Next step

The benchmark requires the existing executable. Keep terminal acknowledgements distinct from native outcomes and preserve refused fixture preparations.

The exact executable is required. Investigate read-only external native tracing of the owned benchmark child before changing any harness accounting. If the installed host cannot do that, establish the blocker and complete the independent Barn path.

The pinned executable is an unstripped x86-64 PIE with `run_interpreter` and `current_task_id` symbols. WSL supports attached uprobes. bpftrace could not compile without `linux/kconfig.h`; libbpf attached without changing kernel settings or the executable. The fixture's eval verb catches errors, so it was replaced for the abort calibration by a normal command verb with debug enabled. Native observations were `outcome 1852236253 0` for success, `outcome 14159531 1` for an uncaught abort, and `outcome 445267866 2` then `outcome 445267866 0` for suspension and resumption, with `incomplete 0`. Sequential 2,000-command control/traced/control medians were 160406/168334/139556 ns, while the respective p99 values were 273860/259021/204305 ns on the small disposable fixture. Raw pilot source and output are under `.tmp/issue-265`. The benchmark still needs to correlate measured command IDs and add a barrier for outcome records buffered by the native observer.

The harness now records foreground and acknowledgement fork task IDs and keeps the measured samples. Toast uses the fork's native return as the barrier before choosing the input's last interpreter outcome. Barn checks the exact command task's native terminal state and the owning command's completion event. The qualified wrapper was also tested on the disposable small TCP fixture, with `outcome 1336328030 0`, `outcome 1526154392 1`, `outcome 1086530435 2`, `outcome 1086530435 0` and `incomplete 0`. The focused Python test run returned `Ran 24 tests ... OK`.

The October and December matched runs in `.tmp/issue-265/matched-20261010` and `.tmp/issue-265/matched-20261206` refused both fixture preparations with `offline bootstrap changed saved task scheduling; original copy and rejected .boot output retained`. Both comparisons recorded both validity flags false. Qualify a disposable source with a schedule-preserving benchmark login before publishing gameplay throughput.

First check earlier harness evidence and owned fixtures for a provisioned checkpoint whose schedule still matches its source. If none qualifies, prepare copies using the established tools and independently validate the scheduled tasks before measuring the two engines.

`experiments/2026-12-05-mongoose-tcp-goodput.md` identifies the October 13 0505 checkpoint and October 11 sound catalog, with both original offline preparations preserving 49 queued and 5 suspended tasks. The archive and both pinned Toast paths matched their recorded checksums. Port 7777 had no listener on either Windows or WSL. Other WSL runs were active during discovery. The preparation driver used one shared disposable checkpoint and temporary login for both engines. The emergency log in `.tmp/issue-265/oct13-20261211T060541Z` says `DUMPING ... finished`.

That preparation verified identical original and prepared schedule rows and retained the receipt beside the single shared checkpoint. The experiment records the prepared input checksum. The Toast run logged `connected_players() covers roster (extra non-roster players: [])` and started settling at one player. The no-observation control follows the observed pair sequentially using the identical prepared checkpoint and catalog.

Observed Toast reported `committed_goodput_valid: true` with no unknown outcomes or transport failures. At one player, 18 committed and one aborted in 9.145 s, with 2.0 committed/s and p50/p99 521.21/2249.85 ms. At 16 players, 48 committed and zero aborted in 8.083 s, with 5.9 committed/s and p50/p99 116.48/8062.88 ms.

The observed comparison returned `terminal valid=True, committed goodput valid=True` and `inputs_match: true`. Barn at one player recorded 305 committed and zero aborted in 8.004 s, 38.1/s and p50/p99 17.12/491.99 ms. At 16 it recorded 771 committed and 2 aborted in 8.622 s, 89.4/s and p50/p99 45.32/1948.33 ms. All four rows were independently recomputed from per-command samples and original native outcome records and had zero unknown outcomes. The terminal-only control recorded 33 and 42 Toast acknowledgements and 113 and 662 Barn acknowledgements. Its comparison returned `terminal valid=True, committed goodput valid=False`. Both runs exited zero with identical measured inputs and settings and no transport failures or broken connections. All eight rows are in `experiments/2026-12-10-mongoose-tcp-committed-goodput.md`.

The TCP experiment supplies the #265 result. #396 still calls for its earlier same-fixture baseline and one-player say target on a different archive. #969 still calls for an explanation or fix for its own recorded throughput-series regression. Neither follows from this run.

The Windows Barn TCP calibration returned `normal 7; abort 8; suspended/resumed 10` and `{7: 'committed', 8: 'aborted', 10: 'committed'}` from native task and command diagnostics. Its structured log is in `.tmp/issue-265/barn-calibration-a3yjl6yr/logs/latest.jsonl`. The observed October schedule changed two interrupted tasks into time-zero suspensions and four indefinite suspended task deadlines from 9223372036854775807 to -1. The December run also introduced queued task 742773752. These retained witnesses identify a fixture preparation blocker independent of native accounting.

The Windows harness launched the owned WSL listener, attached the observer, and shut down both processes using a separate disposable checkpoint. Its capture in `.tmp/issue-265/windows-toast-sqirzy33` recorded `outcome 1390786644 0` and `incomplete 0`. The wrapper's NAT hostname entry was written to a private bind mount.

## PR draft

**Title** Measure native command outcomes in the TCP benchmark

**Body** Correlate each acknowledged input with its foreground task and native outcome. The pinned Toast executable uses a PID-scoped observer. Barn uses its structured command diagnostics. The matched October 13 checkpoint and October 11 catalog yielded 2.0 and 5.9 committed commands/s for Toast and 38.1 and 89.4 for Barn at 1 and 16 players. The experiments record includes successful-command p50/p99, denominators, an acknowledgement-only control and the reproduction command. Closes #265.
