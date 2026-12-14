<!-- codex-stop: 01a276c9-b902-7b62-9d4a-df9ed5a6575e -->
- [x] Establish issue state and related work. | Evidence: GitHub issue open, zero comments, only a bug label event, PR title/body search for 2247 returned [].
- [x] Trace queued login and ordinary commands against Toast and current Barn. | Evidence: WSL Toast source, Mongoose dump and Barn task stacks below.
- [x] Record evidence and limits of the diagnosis. | Evidence: Reproduced with guest and after login, compared with a control, identified which reported exceptions remain unconfirmed.

# Goal

Explain [Barn #2247](https://github.com/MongooseMoo/barn/issues/2247).

## State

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
and time. Barn builtins/tasks.go:579-592 also suspends a non-forked root VM
at yin after 10,000 ticks. The scheduler's worker retention for commands
(engine/scheduler.go:326-336,365-368) does not cover the initial input call.

## Next step

For a fix, keep the current input through commit-only yields, including
login hooks and ordinary verbs. Preserve actual MOO suspension and read
delivery. Check both sequences above and ensure genuine suspensions still
let later input run. Investigation only, no implementation or publication.
