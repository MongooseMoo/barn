# Reducing wasted ticks

Barn runs tasks side by side. When a task is about to save its work and
something it read has changed meanwhile, Barn throws the work away and runs the
task again. The ticks it threw away are the wasted ticks. This is the procedure
for finding where they come from in a real game, such as Mongoose, and removing
them, by changing the game's MOO code, Barn, or both.

ToastStunt runs one task at a time and never runs one again, so a game running
on it wastes none this way. Measure on Barn.

## Why not fix the biggest cause first

A lost task has usually gone stale on several things at once. In one recorded
minute of Mongoose (26 December 2026), 78% of the wasted ticks belonged to tasks
lost for several reasons, and 22% to tasks lost for only one. Take away the
biggest cause and most of those tasks are still lost for the others. Removing the
footstep clash took it from as many as 113 losses a run to none, and total waste
from 43.3% to 42.7%, inside the spread between runs.

So fix patterns, everywhere they occur, and judge by the total.

## The procedure

1. **Measure the whole game.** Run a current save on current Barn, count, and
   write down the wasted share and the useful ticks a second. This is the
   "before" number.
2. **Take every reason of every lost task**, not only the top one, and group them
   by pattern (below).
3. **Find every place in the game that follows the pattern**, by searching its
   code, including places that cost little now. They are the next causes.
4. **Fix the pattern everywhere.** If Barn can make the pattern harmless, fix it
   once in Barn. Otherwise change all the places in the game together.
5. **Measure the whole game again.** Report before and after first, with the
   useful ticks a second beside them. Then go back to step 2.

The game is one system. The before and after are the whole game as it was and
as it is, with its code. A trial of one change on a copy only helps decide
whether to keep that change; it is not the result.

## Patterns

| Pattern | What it looks like | What removes it |
|---|---|---|
| Reading a whole map or list for one entry | Losses on a property where the task needed one key and another key changed | Name the property and the key in the statement |
| Many tasks sharing one value | One queue, timer, cache or "last used" value read and written by unrelated tasks | Keep it per owner, or split it by key |
| Reading what is only going to be replaced | A task reads a timer or a cache to decide whether to write it | Do that in a small task of its own, or write without reading |
| Writing a value that has not changed | Reason `same-value`, or a deadline recomputed a little differently each time | Do not write when nothing changed; keep a promise to a fixed moment |
| Long task, saved only at the end | One verb with many retries and many ticks each, stale on many things and hardly ever on one | Do less in each task, or save before slow work, so less is thrown away |
| A real change | The task relied on what the other one changed | It has to run again. Only a shorter task makes it cheaper |

Splitting a long task is not always a gain: batches of physics events cut
shorter gave the same waste, and saving after every event gave less useful work.
Measure it.

### Reading and writing one entry

Barn keeps tasks apart when they use different entries of one map, if each
statement names the property and the key:

```
value = this.queue[key];
found = maphaskey(this.queue, key);
this.queue[key] = value;
this.queue = mapdelete(this.queue, key);
this.count = this.count + 1;
```

Other forms can make the task depend on the whole map, so that any change to it
loses the task: looping over it, using its `length()` in a result, handing it to
another verb, or naming the property at run time with `this.(name)`.
`this.table:get(key, default)` depends on that one entry when the map prototype's
`get` starts with `{key, default} = args;` and returns
`maphaskey(this, key) ? this[key] | default` for a key that is not a list
(`isEntryLookup` in `compiler/property_plan.go`). The key must be a variable or a
constant, and the call must not be made from `#0`.
`TestSemanticPropertyPair` in `vm/semantic_property_test.go` lists forms that do
and do not merge, including maps held in a variable. Add the form there when
unsure.

Barn follows at most 64 changes *inside* entries (`this.table[a][b] = value`) and
other narrow questions on one property in one task. After that the task depends
on the whole property. Adding a line to a list and trimming it to the same length
counts once however often a task does it. Replacing whole entries (`this.table[a] = row`) has no
such limit, so a task that fills a table should do that. Changing Mongoose's
fixture index from the second form to the first doubled the share of lost work
it had a part in.

ToastStunt copies a map on every write, so one large map written entry by entry
is slow there. While a game still runs on ToastStunt, split the map into parts
and time the change there too.

## How to measure

1. Copy a fresh save of the game, with its `files` directory, to a machine with
   nothing else running. Never use the live game.
2. Put `CONFLICT_CENSUS = 1` in the server's config file, and start it with
   outside connections off:

   ```
   barn serve --db game.db --config census.conf --no-outbound --loopback-moo-listeners --promote-numbers --checkpoint-interval 0 --debug-addr 127.0.0.1:16061
   ```

   Leave out `--promote-numbers` if the game does not use numeric promotion.
   Mongoose does.
3. Wait 90 seconds after the database has loaded, then capture a minute:

   ```
   curl -s http://127.0.0.1:16061/debug/conflict-census > before.json
   sleep 60
   curl -s http://127.0.0.1:16061/debug/conflict-census > after.json
   python scripts/wasted_ticks.py before.json after.json
   ```

4. Repeat at least six times from the same file and take the average. Single
   runs of one save have ranged from 39% to 48%. To compare two versions, take
   turns between them on the same machine. Six runs of each could not settle a
   difference of two points; twenty could.
5. Compare the uncaught errors of the two versions (`barn_logs --group`). A
   change that makes tasks fail also makes them waste less.

The script prints the wasted share, the useful ticks a second, how much was lost
for one reason and for several, and the patterns with their places.
`barn_logs --contention after.json` adds which task lost to which, and at what
line. [Workload diagnostics](workload-diagnostics.md) explains every field.

Four things make a measurement wrong:

- **The clock.** A save is older than the moment it is run, so everything that
  came due in between is late and runs at once. Use a save a few minutes old, or
  a build whose clock starts at the time of the save.
- **Less work done.** Waste also falls when the game simply does less. Compare
  the useful ticks a second, and the `CommittedTicks` in `Verbs` of the verb
  that was changed.
- **A full census.** The script says `INCOMPLETE` when Barn had no room left to
  record every reason. The totals still hold; the list of places does not.
- **A busy machine.** Other work on the machine changes which tasks overlap.
