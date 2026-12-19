Plan: "yup, your ordering. take care of the stuff you can/should take care of, subagents for the rest"
- [x] Run the unchanged test on managed WSL Toast 20x under load | Evidence: scratchpad loop.sh (managed moo-conformance, stock WSL Toast /root/src/toaststunt/build-release/moo, target manifest = stock-wsl-testdb.json + feature.toastcore_fixture true, since without it the case skips "Requires feature: toastcore_fixture"); 2 loops x 10 concurrently with 6 Barn loops, WSL load 38-50 on 16 CPUs: 20/20 "2 passed", 0 skipped.
- [x] Reproduce on Barn (unchanged test, master build) repeatedly under load and record the failure rate. Done when at least one failure with the CI signature, or a measured rate. | Evidence: unchanged master natural rate 0/90 (6 concurrent loops x 15, WSL load 38-50). Diagnostic master build with the hook enqueue moved 50 ms after the banner on a goroutine (publisher descheduled with the input lane free, as when the switch comes from a resumed login slice): 5/20 failures, each "expected value [1, 1, 1, 1, 1, 1, 1, 1, 1], but got [1, 0, 0, 1, 1, 1, 1, 0, 0]", the exact CI signature. Same 50 ms delay on the fixed build: 0/15.
- [x] Write a failing Go test for the cause (server package). Done when it fails on master for the stated reason. | Evidence: server/switch_player_hook_order_test.go, master 10/10 fail for both variants: events = {"probe", "user_connected"}.
- [x] Fix Barn where it breaks. Done when the Go test passes and go vet/gofmt clean. | Evidence: fixed build 30/30 pass; go test ./server ./command ./engine ./builtins -count=1 ok; gofmt -l empty; go vet, staticcheck, golangci-lint (0 issues) on ./command ./server.
- [x] Run the fixed build loops: `bash loop.sh fixedN /root/lifecycle-flake/barn-fixed 15 /root/lifecycle-flake/out-fixed` (6 concurrent, unchanged test). Done when all 90 runs finished and failures counted. | Evidence: 6 concurrent loops x 15 = 90/90 pass (each "2 passed", no skip), WSL load 32-33.
- [x] Re-run the conformance test repeatedly on the fixed build under load. Done when 0 failures over the same count. | Evidence: natural 90/90 pass on bin/barn-linux-fixed; with the 50 ms delayed-publisher diagnostic 0/15 (master diagnostic 5/20).
- [x] Commit with named paths; write PR draft section. | Evidence: commits "Run switch_player hooks before input sent after the connect banner" and this note's update on fix/toastcore-lifecycle-flake; PR draft below. Not pushed, no PR (brief).

# fix-toastcore-lifecycle-flake

## Goal
Find the cause of the intermittent failure of conformance test
server/toastcore_interactive_lifecycle.yaml::toastcore_first_login_and_disconnect_run_lifecycle_hooks
(merge-group job 155721142406, shard 2/4, Q-barn-wsl-x64-04, 2026-12-19T09:00Z:
got [1, 0, 0, 1, 1, 1, 1, 0, 0]) and fix it where it breaks.

## Findings
- Failing values: seen = #0.toastcore_connected_seen held {#0, P, #-1, {P}, ""} with
  P != session_player and P.location != session_location. Items 8 and 9 compare
  against seen[2], so they fail whenever seen[2] is wrong. So: a user_connected
  call for another player ran the instrumented hook after conn1's login wrote it.
- Server log of the failing run (artifact conformance-shard-2,
  conformance-logs/run-20261219-020017.jsonl): wizard conn 2 "switched connection"
  -2 -> #2 at 17.453082; conn 4 (conn1) "logged in" #127 at 17.4598 (the
  instrumented do_login_command logs in on the connect-time empty line);
  "hold #0:user_connected by #108:new n=2" = two user_connected runs.
- ToastCore logs the wizard in via switch_player() inside do_login_command.
  Barn server/connection_manager.go SwitchPlayerWithOptions (~1149-1160) sends
  "*** Connected ***" to the transport, THEN enqueues the user_connected hook as a
  UserHook InputEvent through EnqueueInput (shared inputQueue, routed to the lane
  after lines already in it). The harness (transport.py _consume_login_output)
  stops at "Connected" and immediately sends PREFIX/SUFFIX and the step-1 eval.
  Lines that reach the lane before the hook is enqueued run before it.
- Toast: bf_switch_player (tasks.cc ~2957) -> player_switched (server.cc ~1759)
  queues "*** Connected ***" and sets h->switched; the main loop's shandle pass
  (server.cc ~944-949), right after run_ready_tasks in the same iteration, calls
  user_connected before network_process_io reads any further input. So in Toast
  the wizard's user_connected always runs before any line sent after Connected.
- Cause (reproduced, see checklist): the wizard's user_connected hook was queued
  behind the step-1 eval on the wizard's input lane, so it ran the instrumented
  verb with player #2 and committed after conn1's login hook, overwriting
  toastcore_connected_seen. That needs the hook enqueue to fall behind the
  harness's framed lines, which happens when switch_player is published by a
  resumed login slice (lane idle) and the publishing goroutine is delayed after
  writing the banner (CI: WSL load 40-60). When the switch is published on the
  lane's own worker, the worker is busy, so at most one framed round trip can
  precede the hook and the harness always sends round trips before step 1.

- Natural reproduction on unchanged master (bin/barn-linux-master, built from
  8ce70aaf): 6 concurrent loops x 15 managed runs of the single case, WSL load
  38-50 on 16 CPUs: 90/90 pass, 0 failures. Toast in the same window: 20/20.
- Diagnostic builds (never committed): a 300 ms / 2 s sleep between the banner
  and the hook enqueue did NOT reproduce. The debug log showed why for that run:
  the wizard's "connect Wizard" do_login_command ran synchronously on its input
  lane and the hook still ran before eval1, so in that path the harness's next
  framed line could not overtake it. In a 2 s run the first wizard connection's
  "connect Wizard" do_login_command instead suspended in its own
  connection_name_lookup() (ToastCore #10:connection_name_lookup only skips the
  lookup when the connect-time "" task's setadd to name_lookup_players has
  already committed) and the switch came from a resumed slice, off the lane.
- Go test server/switch_player_hook_order_test.go: a transport that delivers a
  client line the moment "*** Connected ***" is written. Master: both variants
  (switch in the first slice; switch after suspend(0)) fail 10/10 with events =
  {"probe", "user_connected"}. Fixed: 30/30 pass.
- Fix: server/connection_manager.go SwitchPlayerWithOptions enqueues the
  user_disconnected/user_connected (or user_reconnected) hook events BEFORE it
  writes any banner, each carrying a new InputEvent.After channel that is closed
  once the banners are written; server/input_processor.go processInputOnWorker
  waits on After before running the hook, so hook output still follows the
  banner as in Toast. command/input.go adds the After field.

## Suite
No conformance change: the test is correct and Toast passes it 20/20; the
divergence is Barn's.

## PR draft
Title: Run switch_player hooks before input sent after the connect banner

Toast's switch_player() only marks the connection switched; the server loop
calls user_connected (or user_reconnected) right after the slice, before it
reads the connection's next line (server.cc player_switched and the shandle
pass). Barn wrote the "*** Connected ***" banner and only then queued the hooks,
so a line the client sent on seeing the banner could run first.

This made server/toastcore_interactive_lifecycle.yaml::toastcore_first_login_and_disconnect_run_lifecycle_hooks
fail in merge-group job 155721142406 with [1, 0, 0, 1, 1, 1, 1, 0, 0]: the
wizard's user_connected ran after the test had instrumented it and overwrote
the test player's record.

Change: SwitchPlayerWithOptions queues the hook events before writing any
banner; each carries a channel closed once the banners are written, and the
input worker waits on it before running the hook, so hook output still follows
the banner.

Checked:
- New server/switch_player_hook_order_test.go (switch in the first slice, and
  after suspend(0)): fails 10/10 on master, passes 30/30.
- go test ./server ./command ./engine ./builtins; gofmt; go vet, staticcheck and
  golangci-lint on ./command ./server.
- Managed conformance, that case alone, WSL load 32-50: stock WSL Toast 20/20;
  master 90/90 and fixed 90/90 unmodified; with the hook publication delayed
  50 ms after the banner (diagnostic build), master 5/20 fail with the CI values,
  fixed 0/15.
