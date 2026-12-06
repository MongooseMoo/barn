# Goodput and latency series on master

## Goal

Q 2026-11-11, on making the fuzz -> fix -> merge chain run with nobody
reviewing: "we can't have commits that dramatically decrease goodput or
individual player experience". Nothing in CI measured either. This branch
adds the measurement and an alarm. The overall plan is item 7 in
agent-notes/automatic-machine.md in the main checkout.

## State

- .github/workflows/goodput-series.yml: every hour, on a CI runner, when the
  1-minute load average is below 8: five runs of TestMongooseRealWorkload at
  1 and 16 players (warmup 5 s, measure 30 s, GOGC 400, the settings session
  barn-d6 uses), medians kept as artifact goodput-point. Then
  scripts/goodput_series.py compares the newest points with the ones before
  them and opens one issue labelled goodput-alarm on a lasting change for the
  worse. It stops nothing.
- scripts/goodput_harness.sh: the shared pieces both jobs use (copy a pinned
  database and check its checksum, wait for an idle machine, one harness run
  that prints only the result line's numbers and keeps failed output private).
- Job `repin` (pull requests only, after `measure`): when the pull request
  changes FIXTURE or FIXTURE_SHA256 (base pin read from the base commit's
  workflow file with the same awk `pin()` the other workflows use), it builds
  the base commit's engine test binary once, runs it RUNS times on each
  fixture alternating (base, head, base, ...), and `goodput_series.py repin`
  fails the job when the head fixture's median goodput at either level is
  more than SHIFT (10%) below the base fixture's. Without a pin change it
  prints a notice and measures nothing. A missing fixture or a machine that
  stays busy fails the job; it never skips.
- scripts/goodput_series.py + test: parses the harness's result line, makes
  the point, finds a change (newest 3-10 points vs the 8-20 before, at least
  10% worse, one-sided rank test below 1 in 100).
- Fixture: C:\Users\Q\projects\mongoose\db\mongoose.db.new.2026-12-06T0050
  (471275870 bytes) and sound.sqlite.2026-11-09T2239; the workflow checks both
  checksums. The workstation runners reach them under /mnt/c. The six
  mongoose.world guests (barn-ci, barn-ci-02 to -06) hold root:runner 0440
  copies in /var/lib/barn-fixtures with a symlink at the same /mnt/c path;
  hylozoist's PR runners read its own C: copy. Nobody copies a new pin by
  hand: the workstation's scheduled task "Barn - Fixture distribution" runs
  `scripts/distribute_fixture.py sync` every 5 minutes (log
  `%LOCALAPPDATA%\barn\fixture-sync.log`). It reads the pin on master and on
  every open same-repo PR head and uploads any missing dump to each host,
  checked against the pinned SHA-256 (only the workstation key is authorized
  on the guests). `scripts/distribute_fixture.py check` lists what is
  missing. The fixture must exist in the workstation's directory first. The
  old pin must stay at its path too: the re-pin gate measures both. The pin
  moved from the
  2026-11-12T0055 snapshot on 2026-12-04: that snapshot predates the room
  `sight_for` narrowing of `forbids("see_inside")`, so its #330 look in #1902
  asked all 286 handlers about each of 281 objects. The alarm compares points
  on one fixture only, so the series restarts.
- The 2026-12-05T0646 pin cost master about 9x at 16 players (755/s on
  2026-11-12T0055, 69/s on 0646) and the alarm could not see it. The cause
  was the world: every say wrote $events.deliveries (93.7% of lost commits).
  The live fix went in at about 08:10 UTC on 2026-12-05; on 2026-12-06T0050,
  taken after it, the same master build measured 16p 297/283/288 against
  85/68 on 0646 (WSL, CI settings, alternating rounds), 1p 31/42/37 against
  19/19/24. The pin moved to 0050 on 2026-12-06.
- Labels goodput-alarm, conformance-suite-alarm and needs-decision created
  in the repository on 2026-11-12 (the last two are used by workflows
  already on master and did not exist).

## Decisions and why

- A point is taken on each push to master, not only hourly (added
  2026-11-12 on branch ci/goodput-on-merge). The hourly schedule started no
  run in its first two slots (05:17 and 06:17 UTC), and GitHub's
  documentation for the schedule event says runs "can be delayed during
  periods of high loads" and "some queued jobs may be dropped"; the fuzz
  controller's `7,37 * * * *` schedule started six runs in 32 hours here.
  A point per merge also names the commit a change arrived with.

- No verdict before a merge. Two 16-player runs of one commit gave 892 and
  707 commands/s on this dump (barn-d6, 2026-11-12), and Daly et al. 2020
  found per-run thresholds useless at MongoDB (papers/Daly_2020_...). The
  alarm comes after the merge, once three points show the change.
- The harness's output is never printed or uploaded: the dump holds real
  players' data and this repository's Actions logs are public. Only the
  result line's numbers leave the runner. A failed run therefore says only
  that it failed.
- A new dump makes a new series: points carry the fixture's checksum and
  only points on the newest fixture are compared (barn-d6: per-command
  allocations rose from about 34k to 43-45k between two dumps).
- A fixture re-pin is gated on goodput (2026-12-05). The alarm compares
  points on one fixture only, so a re-pin restarts the series and hides
  whatever the new world costs: #1678 moved the pin from 2026-11-12T0055 to
  2026-12-05T0646 and master's 16-player goodput fell from about 755/s to
  about 69/s (1 player 68/s to 41/s) with no alarm. The cause was the world
  (Mongoose's $events shared map), not Barn. Q: "the whole point of the
  goodput alarm is to prevent this". The gate holds the engine fixed (the
  base commit's) so only the database differs, alternates runs so machine
  drift falls on both sides, and reuses the alarm's 10% SHIFT.
- The pull_request trigger on the workflow and its scripts exists so a change to the
  measurement runs once before it merges; such a point is named apart and is
  not in the series.

## Surprises

- First Linux run (this pull request's own, master before #783, load 9-13
  while the pull request's CI ran): about 105 s per run; 1 player 19-22/s,
  p50 38-43 ms; 16 players 157-225/s. barn-d6 then measured Windows on the
  same dump and settings: 1 player 21/s, p50 36.8 ms. So the low 1-player
  figure belongs to this dump (barn-d6 sees about 260k allocations per
  command at 1 player against 43-45k at 16, and suspects the world's own
  restored tasks; not diagnosed), not to Linux.
- Four of five 16-player runs logged `uncaught=1`. barn-d6 finds the same
  single error in every 16-player run on this dump on Windows: E_MAXREC in a
  forked weather task restored from the checkpoint, not a measured command.
  The first version of the script refused a point for any uncaught error and
  so refused every point; it now records the count and refuses only failed
  commands. Whether Toast raises that E_MAXREC is unchecked.

## Unverified

- Memory use of the harness on the runners.
- The change limits (10%, 1 in 100, 3 points): chosen before any real series
  existed. Revisit once about 30 points exist.
- Hourly points during busy hours: the idle limit may skip most of them.

## Next step

Read this pull request's own run: does the harness pass on Linux, how long
and how much memory. After merge, read the first scheduled runs and the
first 10 points' spread.
