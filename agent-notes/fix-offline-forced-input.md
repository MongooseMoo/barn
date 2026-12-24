# Run a line forced on an object without a connection

Plan: "Make it so!"

## Goal

`force_input()` on an object without a connection runs the line as that
object's command, and `queue_info()` and `read()` see its queue, as on Toast.
Barn dropped the line and reported no queue.

- [x] Same script on both engines | `moo-conformance --moo-suite-path=builtins/force_input_unconnected.yaml` | Done when: passes on the live Toast build and on Barn | Evidence: 2 passed on each; fails on Barn without the change
- [x] Queue lifetime and login | `go test ./server -run "ForcedInputRuns|LoginDiscards"` | Done when: ok | Evidence: ok
- [ ] CI is green | `gh pr checks --watch` | Done when: no failing check
- [ ] Merged | `gh pr view --json state` | Done when: MERGED

## Decisions and why

- `server/offline_queue.go` holds one queue per such object. It ends when it
  has no line and the object owns no queued task (Toast, end of
  `run_ready_tasks`), checked whenever the queue is looked up.
- Such objects share input lane 0, so their commands run one after another, as
  every command does on Toast.
- A login discards the lines waiting for its player (`do_login_task`).

## Surprises

- Found by running the game's own test suites on both servers: its
  `type_command` helper and its computer-run characters both use this.

## Next step

Watch CI, merge.
