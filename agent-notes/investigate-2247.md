<!-- codex-stop: 01a276c9-b902-7b62-9d4a-df9ed5a6575e -->
- [ ] Publish the fix as a PR against MongooseMoo/barn master closing #2247.
- [ ] Verify required CI, the two-parent queue merge and issue closure.
- [x] Reproduce #2247 in an automated input regression. | Evidence: TestInputOrderAtYin failed in all four cases before the fix and passed afterward.
- [x] Keep login and command input ordered through yin while preserving real suspensions. | Evidence: All cases in server/yielded_command_test.go passed, including TestInputYinBetweenReads and TestInputYinBelowMinimumReleasesInput.
- [x] Verify both Mongoose sequences and run the pinned Elle checker. | Evidence: TestDiagnose2247 matched both sequences, and all three Elle shards exited zero with 10 true and 26 expected false verdicts.
- [x] Establish issue state and related work. | Evidence: GitHub issue open, zero comments, only a bug label event, PR title/body search for 2247 returned [].
- [x] Trace queued login and ordinary commands against Toast and current Barn. | Evidence: WSL Toast source, Mongoose dump and Barn task stacks below.
- [x] Record evidence and limits of the diagnosis. | Evidence: Reproduced with guest and after login, compared with a control, identified which reported exceptions remain unconfirmed.

# Goal

Diagnose, fix and merge [Barn #2247](https://github.com/MongooseMoo/barn/issues/2247).

## State

Fixed locally. builtins/tasks.go:586 uses the invocation's existing admission
class (internal/admission/scope.go:44) to omit the extra transaction split
while servicing input. A low budget still suspends. The scope follows the
current invocation, including a synchronous read reply, so scheduler-driven
continuations still have the optimization. Long synchronous commands can
run larger transactions. Throughput under contention was not measured.

The in-process replay with production builtins on the same December 13 dump
produced zero refusals in both blocks and drained the guest's non-forked
tasks each time. P is Parlor, W is the listening message, L is Landing.

    BLOCK 0 remaining=0
    BLOCK 0 rooms=PWLPLPLPPP expected=PWLPLPLPPP
    BLOCK 1 remaining=0
    BLOCK 1 rooms=LPLPLPPP expected=LPLPLPPP
    --- PASS: TestDiagnose2247 (62.66s)

WSL Debian Java 21, pinned Elle CLI, 40 rounds per seed. Both list-append
and rw-register returned true for seeds 412, 395 and 396, with 481 suspends
and 14 forks per seed. The healthy lifecycle check passed and its injected
fault was rejected. Histories, manifests and witnesses remain in
/tmp/barn-2247-elle-0, /tmp/barn-2247-elle-1 and /tmp/barn-2247-elle-2.

## Original failure

The reporter sent guest, three up/down pairs and two looks in one write.
On fetched master, server/input_processor.go:641-654 takes each line in order,
but engine/task_runtime.go:915-917 returns after one slice. A suspension
requeues the task (engine/task_attempt.go:458-462 and engine/task_runtime.go:551).
The same one-slice call handles user_connected (engine/task_factory.go:209).
The login result sets the player at server/input_login.go:181-182 before
calling user_connected at line 265. The guest was already in #4241 when
the first up arrived. The unfinished work was the connection hook's room
look and welcome. At server/input_processor.go:1059-1069 the next command
can read the location before the prior movement has changed it.

## Decisions and why

Separate command dispatch, task suspension and delivery of output.
Used a temporary Go test overlay against server.InputProcessor.EnqueueInput
and recordingTransport. Loaded mongoose.db.new.2026-12-13T2304 read-only,
copied the local Barn sound catalog, disabled outbound networking, enabled
number promotion and ran server_started. No TCP listener or restored task
backlog. The dump date matches the report, its exact identity is unknown.
Toast evidence is the WSL source and the reporter's comparison.

On master after PR #2251, sent the initial blank line and then the nine
reported lines together. The welcome followed the movement output. Four
directions produced "You can't go that way." The first command released
the input worker in relocation preparation, before the native move.

    YIN task=1702 ticksLeft=4987943 stack=user_connected/confunc/look_self/scene_lines/sight_for/light_context/light_samples/light_record/filter
    INPUT "guest" player=2272 loc=4241 task=1686 state=completed gen=0
    YIN task=1952 ticksLeft=4973090 stack=up/:invoke/:move/traverse_exit/moveto/moveto/moveto/move_as_owner/bf_move/announce_event
    INPUT "up" player=2272 loc=4241 task=1952 state=queued gen=1

Control on the same build, setting CanSuspend false only on a copy of the
execution passed to yin. This skips the extra commit while preserving the
low-tick and low-time path. The welcome came first, all six moves completed
with generation zero, and the two looks showed the Parlor. Zero refusals.

On master after PR #2252, sent guest alone and waited for the player's
non-forked tasks to drain before sending only the eight remaining lines.
Four refusals again. Task 3216 was still doing its arrival look after the
next down had completed. All the player's non-forked tasks drained.

    BLOCK 0 remaining=0
    OUTPUT You start listening to mongoose.
    BLOCK 1 control=false
    YIN task=3216 ticksLeft=4973090 stack=up/:invoke/:move/traverse_exit/moveto/moveto/moveto/move_as_owner/bf_move/announce_event
    INPUT "up" player=2272 loc=4241 task=3216 state=queued gen=1
    INPUT "down" player=2272 loc=4243 task=3311 state=completed gen=0
    YIN task=3216 ticksLeft=9986197 stack=up/:invoke/:move/traverse_exit/moveto/moveto/moveto/move_as_owner/bf_move/enterfunc/look_self/scene_lines/sight_for/light_context/light_samples/light_record/filter
    BLOCK 1 remaining=0

Excluded the initial timed samples from the post-login conclusion. One
still had user_connected after five seconds and another still had a down
from the first block. Both baseline and control logged separate forked
event_effects_changed errors from bf_exec. None of the three specific
command exceptions in the report reproduced. In the dump #1584:bf_move
lines 11 and 20-22 check location, validity, incarnation and owner across
announce_event, which calls yin at #1:announce_event lines 53 and 92.
The exception alone cannot identify which condition changed.

## Surprises

WSL Toast src/tasks.cc:1675,1767-1769 runs one input at a time and
src/execute.cc:3606-3609 returns immediately from yin with enough ticks
and time. Before the fix Barn builtins/tasks.go:579-592 also suspended a non-forked root VM
at yin after 10,000 ticks. The scheduler's worker retention for commands
(engine/scheduler.go:326-336,365-368) does not cover the initial input call.

## Next step

Deliver through the protected master merge queue. PR #2207 changes the
caller builtins in the same file and is independent. No deployment requested.
