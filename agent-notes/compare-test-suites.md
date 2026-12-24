# Run the world's own tests on Toast and on Barn

Plan: step 6 of the switch plan, "Run in-game test suites on both servers from the same save; fix differences", and "Make it so!"

## Goal

Every suite the world declares runs on both servers from one save, and any test
with another outcome on Barn is known by name.

- [x] The scenario and comparison pass their tests | `python -m unittest test_mongoose_suites_scenario test_bench_players` | Done when: OK | Evidence: with the runner's own tests, 64 ran under Linux, OK
- [x] Two suites run on both servers | `python scripts/run_mongoose_gameplay.py --scenario suites --suites "#N,#N"` | Done when: both manifests say complete | Evidence: both complete, 80 tests each, 0 differ
- [ ] All suites run, Toast twice | `python scripts/compare_suite_results.py` | Done when: it prints the differences
- [ ] CI is green | `gh pr checks --watch` | Done when: every check passed
- [ ] Merged | `gh pr view --json state` | Done when: MERGED

## State

Every suite is running in four shares on a second machine: Toast, Barn, Toast
again, with 300 seconds a suite.

## Decisions and why

- A scenario of `run_mongoose_gameplay.py`, which already starts either server
  on a private copy with no network, and stops and checks it.
- Suites run one after another, each in its own task with a time limit, so one
  that hangs costs only itself. `--suites 2/6` shares the work between servers.
- A failing test is a result: many fail for want of a network or programs, and
  only a difference between the servers matters.
- Toast runs twice. A test whose outcome varies there is listed apart.
- Results of a real world stay on the owner's machines and out of this repository.

## Surprises

- `bootstrap_control_account` refused saves with a task waiting for input.
  Toast loads such a task as suspended and due at once (`read_task_queue`), so
  the check now expects that.
- uv's Python 3.13 build has no `os.pidfd_open`; the runner needs Debian's.

- Two of four Toast runs started at once failed `verify_owned`: it read
  `/proc/PID/cmdline` before exec had filled it. It now runs after the port
  opens, as Barn's already did.

## Next step

Compare the shares of the full run, then fix what differs.
