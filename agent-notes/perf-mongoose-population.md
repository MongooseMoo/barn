<!-- codex-stop: 01a27fe6-ec92-7663-9421-604edcb30118 -->
- [x] Build an opt-in, disposable population of distinct player and room objects with physics running. | Evidence: Debian smoke3.txt reports 3 synthetic players and 191/191 commands completed across all five shapes. smoke3-players3.pprof includes #9655:set_wakeup and #2700:settle_heat.
- [x] Measure 64 through 1000 active sessions, retain failures and resource results and commit for parent delivery. | Evidence: sessions64.txt through sessions1000.txt, corresponding MOO profiles and runtime logs in the private output directory. Both tables below retain the failed runs. The fixture and deadline regressions accompany this note.

# Goal

Measure actual Mongoose commands beyond the available roster.

# State

The resident harness limits concurrency to the available player roster. Its
command path already waits for terminal acknowledgements and counts only
successful returns. Debian WSL provides 16 CPUs and unshare --net shows only
loopback in state DOWN. Private original.db and catalog.sqlite SHA-256 digests
are 182b97e4f107ab46a2a9e8a7032a4d24e1ac673876064fef61f84450330656f1
and 4ad3e80f30d741be3a2906c4948ee8f88d9517a1e8a81d5bcb866d8e4476f75e.

The workload now uses a CommandWorker per session as in
server/input_processor.go connectionWorker, with one outstanding command per
player and no think time. TestSyntheticResidents and the command completion
checks passed. With this path smoke3new.txt reports 201/201 completions, 0
unsettled. The MOO profile (ticks) includes #9655:set_wakeup, #20679:look,
#410:say, #410:i, #410:@who and #2700:home. Files are private in Debian
under /tmp/barn-capacity-1216/population.
The initial engine.test SHA-256 is
7f1734e5d04071a1294f77d58ab16886c455b9b60f51f44324cb74a1cdf21011.
The sessions.test SHA-256 after adding telnet session setup is
5ec0120d51d83bf7bd1fc4b15b14af41aad1511aa56b100a611a92dd050894be.

### Initial cold-session runs

The paired TCP run finished before this staircase began. A row with any
failures or unacknowledged flushes cannot establish sustainable capacity.
The completion rate uses only successful commands divided by elapsed time
including drain. Percentiles include only successful commands.

| Players submitting | Players with a completion | Commands completed / submitted | Failed | Unsettled at return | Completed/s | p50 / p95 / p99 (ms) | Drain (s) | Peak RSS (KiB) |
| ---: | ---: | ---: | ---: | ---: | ---: | --- | ---: | ---: |
| 64 | 51 | 3667 / 3711 | 44 | 25 | 230 | 30.43 / 329.07 / 580.46 | 0.918 | 6732680 |
| 128 | 96 | 3196 / 3280 | 84 | 31 | 174 | 37.27 / 278.86 / 4778.74 | 3.375 | 7076816 |
| 256 | 166 | 449 / 656 | 207 | 0 | 20 | 907.83 / 13084.24 / 14603.39 | 6.916 | 6692804 |
| 512 | 343 | 1345 / 1687 | 342 | 62 | 46 | 796.77 / 13955.98 / 14623.53 | 14.490 | 7223356 |
| 1000 | 483 | 757 / 1584 | 827 | 13 | 25 | 6035.27 / 14195.02 / 14813.08 | 14.843 | 7283380 |

active64.txt records 44 failed say commands, 609 conflicts and 610
retries. Two saved deadline stacks include #5959:_enqueue via
#1:announce_event from #2700:say. The measured MOO profile gives #410:say
32.90% and #410:@who 30.46% of ticks inclusively.
active128.txt records 84 say deadlines, 1250 conflicts and 1250 retries.
#3815.telnet_states[] was the sole loss on 225 of 609 conflicts at 64,
and 678 of 1250 at 128. The 128-player profile shows #410:@who 47.70%
and #9655:set_wakeup 9.01% of ticks. These are inclusive tick counts,
and overlapping wall phases such as readmission are separate.
At 256 the same telnet map was the sole conflict in 851 of 1024 losses.
At 1000 all 184 who commands failed.

The checkpoint's login code calls $telnet:switch_connection, which moves
the session to the new player and sets gmcp_session. The in-process
benchmark skips login. The synthetic fixture now calls $telnet:session_for
after installing its connections, verifying session.connection, the
gmcp_session reference and the canonical telnet_states entry before timing.
This separates first-connection negotiation from ordinary commands.

### Sessions initialized before timing

| Players submitting | Players with a completion | Commands completed / submitted | Failed | Unsettled at return | Completed/s | p50 / p95 / p99 (ms) | Drain (s) | Peak RSS (KiB) |
| ---: | ---: | ---: | ---: | ---: | ---: | --- | ---: | ---: |
| 64 | 61 | 3920 / 3963 | 43 | 12 | 239 | 26.70 / 303.29 / 921.42 | 1.430 | 6677468 |
| 128 | 113 | 3536 / 3643 | 107 | 48 | 208 | 34.92 / 317.12 / 1231.93 | 1.978 | 7146456 |
| 256 | 188 | 2238 / 2410 | 172 | 78 | 119 | 43.50 / 6083.38 / 9986.18 | 3.847 | 7302696 |
| 512 | 386 | 1719 / 2179 | 460 | 156 | 60 | 260.28 / 8605.63 / 14736.43 | 13.783 | 7489268 |
| 1000 | 611 | 1895 / 2655 | 760 | 167 | 63 | 2999.42 / 14490.33 / 14934.53 | 14.998 | 8856452 |

Every step failed the 15-second deadline for some commands. At 1000,
all 274 who commands and 486 of 776 say commands missed the deadline.
The remaining commands completed, including 940 look, 282 inventory and
383 home commands. #56.feature_task was the sole conflict in 361 of 1744
losses. #9655:set_wakeup accounted for 12.91% of inclusive MOO ticks.
This workload does not support a claim of 1000 active players.

At 64, 128 and 256 all command failures were say. In sessions64-logs/latest.jsonl,
say task 2136411931 reports async_work 267199 ns, resume_to_vm 2667034341
ns and a later readmission of 9806371920 ns. It missed its 15-second deadline.
At 512, say missed 256 deadlines and who missed 204. #56.feature_task was
the sole conflict in 131 of 1288 losses.
At 256 #410:@who took 65.40% of inclusive ticks, #9655:set_wakeup 9.66%,
and #56.feature_task was the sole conflict in 94 of 874 losses. The 128-player
run ended near the next paired TCP startup. The remaining steps share the
same 16 logical CPUs (0-15) with that run. These shared-host observations
include variable background CI load and are unsuitable for speedup ratios.

# Decisions and why

Use StoreTxn.CreateObject and MoveObject to create distinct #410 players
and #2700 rooms after startup and home repair. The repair iterates every
player and calls home:accept, so adding synthetic residents beforehand
would change that boot workload. Keep the normal scheduler, native commands,
no external traffic and bounded drain. Run each level in a fresh process so
the affected number of players is explicit and earlier failures cannot carry over.
The in-memory connections discard notifications, so this measures terminal
command execution and excludes login, sockets and client rendering.

### Reproduction

Use Debian WSL, Go 1.27.1 linux/amd64, 16 logical CPUs. From this source
tree, with the two disposable inputs at the base path, use a new private
output directory. One invocation per N in 64, 128, 256, 512, 1000. The
writable sound catalog and other SQLite files live on a new tmpfs per run.
Include startup and drain for process RSS, exclude startup for the MOO profile.

```sh
set -euo pipefail
N=64
base=/tmp/barn-capacity-1216
dest=$base/population
mkdir -p "$dest/engine" "$dest/files"
go test -c -o "$dest/sessions.test" ./engine
cd "$dest/engine"
export BARN_MONGOOSE_DB=$base/original.db BARN_MONGOOSE_SOUND_DB=$base/catalog.sqlite
export BARN_MONGOOSE_BENCH=1 BARN_MONGOOSE_SYNTHETIC=1 BARN_MONGOOSE_PLAYERS=$N
export BARN_MONGOOSE_WARMUP=0s BARN_MONGOOSE_MEASURE=15s BARN_MONGOOSE_COMPLETION_TIMEOUT=15s
export BARN_MONGOOSE_GOGC=400 BARN_MONGOOSE_MEMSTATS=1 BARN_RUNTIME_DIAGNOSTICS=1
export BARN_MONGOOSE_MOOPROFILE=$dest/sessions$N BARN_MONGOOSE_LOG_DIR=$dest/sessions$N-logs
/usr/bin/time -v timeout -k 5 135 unshare --net --mount -- bash -e -u -o pipefail -c \
  "mount -t tmpfs -o size=4g,mode=700 tmpfs ../files; ip addr; exec $dest/sessions.test -test.v -test.timeout=120s -test.run=^TestMongooseRealWorkload$" \
  2>&1 | tee "$dest/sessions$N.txt"
```

# Surprises

The one-second smoke printed gc_share=NaN% when no GC occurred. The second
one reports n/a for no CPU sample. Synchronous dispatch can also return
with both the terminal flush and deadline channels closed. The harness
now rejects late returns regardless of which channel wins the select.

# Next step

Hand off the local branch for publication. Prioritize investigation of
say readmission delays and @who at larger rosters. Reports include all
failure categories, task identity, conflict census and execution profiles.
