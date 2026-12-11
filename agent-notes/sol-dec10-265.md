<!-- codex-stop: 01a2627b-688e-7ed1-932b-637e861e4800 -->
- [ ] Trace terminal accounting on both engines and repair the existing harness
- [ ] Measure valid matched 1-player and 16-player TCP runs and preserve evidence

## Goal

Measure committed command goodput and p50/p99 over matched real Mongoose TCP cohorts.

## State

The existing TCP probe forks and polls `task_stack(last_input_task_id)` before sending a nonce. `run_window` currently counts that nonce as a successful completion. The disposable fixture can acknowledge a normal return, a handled abort or a killed task the same way.

## Decisions and why

Preserve native command dispatch. The exact outcome has to come from the native task boundary before its result and identity are lost. A MOO wrapper around the command changes the dispatch or call-stack behavior under measurement. Inspecting traceback text cannot recover handled aborts.

## Surprises

`scripts/bench_players.py` pins `/root/src/toaststunt-mongoose-login-20260917/build-release/moo`. Its checkout and `/root/src/toaststunt-mongoose` both show the same source revision. The pinned binary has no `finished_tasks` registration and `SAVE_FINISHED_TASKS` is disabled. Even the optional source implementation records `suspended` and per-run timing without a normal-versus-aborted terminal field. Toast's native `execute.cc` retains `OUTCOME_ABORTED` through an error hook that handles the error without printing a traceback. `tasks.cc` assigns the foreground ID and discards the outcome at the native boundary. Barn emits terminal task diagnostics, but the current symmetric probe never carries them to the verdict.

## Next step

Choose whether the acceptable Toast oracle may be rebuilt from the pinned source in an isolated directory with a measurement-only native outcome event, or must remain the existing executable. The latter cannot supply committed goodput through its current public outcome surface. Keep terminal-only results distinct while that choice is unresolved.
