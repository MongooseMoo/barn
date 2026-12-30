"""Keep a series of player goodput and latency on master and report a lasting change for the worse.

Each point is the median of several runs of the real-workload harness
(engine/mongoose_real_bench_test.go, TestMongooseRealWorkload) at 1 and 16 players
on one commit. One run cannot judge a commit: two 16-player runs of the same commit
have differed by 26% (892 and 707 commands/s on 2026-11-12). So nothing is decided
before a merge. After merges, the newest points are compared with the points before
them, as MongoDB does for its performance tests (Daly et al. 2020), and a change is
reported only once at least three points sit on the far side of it.

Three series are watched: commands/s at 16 players (lower is worse), p99 latency at
16 players and p50 latency for one player (higher is worse). A change is reported
when the newest 3 to 10 points differ from the 8 to 20 before them by at least 10%
in the worse direction and a one-sided rank test puts that at less than 1 in 100
by chance, and the commit differs on the two sides of the split. Points from before
the newest closed goodput-alarm issue was closed are left out.

An alarm only reports. `check --open-issue` opens one issue labelled goodput-alarm
(none while one is already open); nothing is stopped or switched off.
"""

import argparse
import io
import itertools
import json
import math
import random
import re
import statistics
import sys
import zipfile
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
from conformance_suite_alarm import api, investigate, last_closed, when  # noqa: E402

RESULT = re.compile(r"players=(\d+) goodput=(\d+)/s failed=(\d+) uncaught=(\d+) .*? p50=(\S+) p99=(\S+) p999=(\S+)")
DELIVERY = re.compile(r"fork service :_head first_dispatch=(\d+) .*? completed=(\d+) killed=(\d+) overdue=(\d+)")
SWEEP = re.compile(r"deferred GC sweep service=([\d.]+(?:us|ms))")
PAUSES = re.compile(r"sweep pauses count=(\d+) stopped=(\S+) reach=(\S+)(?: gave_up=(\d+))?")
FAILURES = re.compile(r"command failures quota=(\d+) timeout=(\d+) unsettled=(\d+) other=(\d+)")
LOAD_AFTER = re.compile(r"^load_after=([0-9.]+)$", re.MULTILINE)  # appended by the workflow
WORKFLOW = "goodput-series.yml"
ARTIFACT = "goodput-point"
LABEL = "goodput-alarm"
KEEP = 40            # newest points read
AFTER = range(3, 11)  # points that may sit after a change
BEFORE = (8, 20)     # fewest and most points compared before it
SHIFT = 0.10
CHANCE = 0.01
EXACT = 20000        # enumerate every split up to this many, sample this many beyond
# (title, players, field, +1 when higher is worse / -1 when lower is worse, unit)
WATCHED = (
    ("Commands per second at 16 players", "16", "goodput", -1, "/s"),
    ("p99 latency at 16 players", "16", "p99_ms", +1, " ms"),
    ("p50 latency for one player", "1", "p50_ms", +1, " ms"),
)


def milliseconds(text):
    """The harness prints a latency as 12.34us or 12.34ms."""
    number, unit = float(text[:-2]), text[-2:]
    if unit not in ("us", "ms"):
        raise ValueError(f"unknown latency unit in {text!r}")
    return number / 1000 if unit == "us" else number


def run_results(output):
    """Numeric results by level. The fork report immediately precedes its level's summary."""
    results = {}
    start = 0
    summaries = list(RESULT.finditer(output))
    for index, match in enumerate(summaries):
        players, goodput, failed, uncaught, p50, p99, p999 = match.groups()
        row = {"goodput": float(goodput), "p50_ms": milliseconds(p50), "p99_ms": milliseconds(p99),
               "p999_ms": milliseconds(p999), "failed": int(failed), "uncaught": int(uncaught)}
        delivery = DELIVERY.search(output, start, match.start())
        if delivery:
            row.update(zip(("dispatched", "delivered", "killed", "overdue"), map(int, delivery.groups())))
        errors = FAILURES.search(output, start, match.start())
        if errors:
            row.update(zip(("quota", "timeout", "unsettled", "other_failures"), map(int, errors.groups())))
        end = summaries[index + 1].start() if index + 1 < len(summaries) else len(output)
        sweep = SWEEP.search(output, match.end(), end)
        if sweep:
            row["sweep_ms"] = milliseconds(sweep[1])
        pauses = PAUSES.search(output, match.end(), end)
        if pauses:
            row.update(sweep_count=int(pauses[1]), sweep_stopped_ms=milliseconds(pauses[2]),
                       sweep_reach_ms=milliseconds(pauses[3]))
            if pauses[4] is not None:
                row["sweep_gave_up"] = int(pauses[4])
        results[players] = row
        start = match.end()
    return results


def point(outputs, levels):
    """Median of each number over the runs; raises when a run lacks a level or a command failed."""
    runs = [run_results(output) for output in outputs]
    medians = {}
    for level in levels:
        for number, results in enumerate(runs, 1):
            if level not in results:
                raise ValueError(f"run {number} has no result for {level} players")
            if results[level]["failed"]:
                raise ValueError(f"run {number} at {level} players: {results[level]['failed']} commands failed")
        # Uncaught errors are recorded, not refused: tasks restored from the dump raise
        # their own (one E_MAXREC in a weather task per 16-player run on the 2026-11-12 dump).
        medians[level] = {}
        for field in runs[0][level]:
            if field == "failed" or not all(field in results[level] for results in runs):
                continue
            values = [results[level][field] for results in runs]
            medians[level][field] = statistics.median(values)
            if field in ("goodput", "p999_ms", "overdue", "sweep_ms"):
                medians[level][field + "_runs"] = values
    return medians


def chance(before, after):
    """One-sided chance that points drawn alike rank `after` at least this far above `before`."""
    pooled = before + after
    order = sorted(pooled)
    rank = {value: (order.index(value) + len(order) - order[::-1].index(value) + 1) / 2 for value in set(pooled)}
    seen = sum(rank[value] for value in after)
    count = len(after)
    if math.comb(len(pooled), count) <= EXACT:
        sums = [sum(rank[value] for value in chosen) for chosen in itertools.combinations(pooled, count)]
    else:
        draw = random.Random(0)
        sums = [sum(rank[value] for value in draw.sample(pooled, count)) for _ in range(EXACT)]
    return sum(1 for total in sums if total >= seen) / len(sums)


def change(values, worse, commits=None):
    """The newest points that are lastingly worse than the points before them, or None.

    Of the splits that qualify, the one least likely by chance is where the change is.
    With commits (one per value), a split only counts where the commit differs on its
    two sides: the scheduled runs measure an unchanged commit again, and a shift
    between two points of one commit is the machine, not the code (issue #829 named
    cf2f49f483e4...cf2f49f483e4 as its change).
    Returns (points after the change, median before, median after, shift as a fraction).
    """
    found, least = None, CHANCE
    for after_count in AFTER:
        before = values[max(0, len(values) - after_count - BEFORE[1]):len(values) - after_count]
        after = values[len(values) - after_count:]
        if len(before) < BEFORE[0]:
            break
        if commits and commits[-after_count - 1] == commits[-after_count]:
            continue
        was, now = statistics.median(before), statistics.median(after)
        shift = (now - was) / was
        if shift * worse < SHIFT:
            continue
        signed = (lambda xs: xs) if worse > 0 else (lambda xs: [-x for x in xs])
        odds = chance(signed(before), signed(after))
        if odds < least:
            found, least = (after_count, was, now, shift), odds
    return found


def findings(points):
    """One sentence per watched series that changed for the worse; points are oldest first."""
    reasons = []
    for title, level, field, worse, unit in WATCHED:
        series = [(p["commit"], p["levels"][level][field]) for p in points if level in p["levels"]]
        hit = change([value for _, value in series], worse, [commit for commit, _ in series])
        if hit:
            after_count, was, now, shift = hit
            last_good, first_bad = series[-after_count - 1][0], series[-after_count][0]
            reasons.append(f"{title} moved {shift:+.0%}: median {was:.4g}{unit} before, {now:.4g}{unit} over the "
                           f"newest {after_count} points. The change is in {last_good[:12]}...{first_bad[:12]}.")
    return reasons


def issue(reasons, repo, run_url):
    lines = ["Player goodput or latency on master changed for the worse and stayed there:", ""]
    lines += [f"- {reason}" for reason in reasons]
    lines += ["", f"Measured by {run_url}; each point is the median of several harness runs "
              f"(https://github.com/{repo}/actions/workflows/{WORKFLOW}).",
              "Nothing has been stopped. Close this issue when the change is fixed or explained; "
              "no new one is opened while it is open."]
    return {"title": "Player goodput or latency got worse on master", "body": "\n".join(lines), "labels": [LABEL]}


def past_points(repo):
    """Points from the newest successful runs on master, oldest first."""
    runs = api(f"repos/{repo}/actions/workflows/{WORKFLOW}/runs?branch=master&status=success&per_page={KEEP}")
    points = []
    for run in runs["workflow_runs"]:
        for artifact in api(f"repos/{repo}/actions/runs/{run['id']}/artifacts")["artifacts"]:
            if artifact["name"] == ARTIFACT and not artifact["expired"]:
                archive = zipfile.ZipFile(io.BytesIO(api(f"repos/{repo}/actions/artifacts/{artifact['id']}/zip", raw=True)))
                points.append(json.loads(archive.read("point.json")))
    return sorted(points, key=lambda p: p["measured_at"])


def repin(base_outputs, head_outputs, levels):
    """Goodput on a newly pinned fixture against the old one, the same engine running on both.

    A new pin restarts the series, so the alarm above cannot see a slower world arrive
    with it. Returns one (players, base median, head median, shift as a fraction, worse)
    per level; worse is True when the head fixture's median is more than SHIFT below the
    base fixture's. Raises as point() does for a run without a level or with failed commands.
    """
    was, now = point(base_outputs, levels), point(head_outputs, levels)
    rows = []
    for level in levels:
        before, after = was[level]["goodput"], now[level]["goodput"]
        if before <= 0:
            raise ValueError(f"the base fixture's median goodput at {level} players is {before:g}/s")
        shift = (after - before) / before
        rows.append((level, before, after, shift, shift < -SHIFT))
    return rows


def same_series(points):
    """Points measured like the newest one: on its database and on its runner.

    A different database or machine gives different numbers. Points from before the
    series moved to the cluster name no runner, so they are never compared with it.
    """
    return [p for p in points if all(p.get(key) == points[-1].get(key) for key in ("fixture", "runner"))]


def after_close(points, closed):
    """Points measured after the newest alarm issue was closed (all of them when none was).

    Closing the issue says its change is fixed or explained; the series starts again
    there, so the comparison needs BEFORE[0] new points before it can report again.
    """
    return [p for p in points if closed is None or when(p["measured_at"]) > closed]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    make = commands.add_parser("point", help="print one point from harness run outputs")
    make.add_argument("--commit", required=True)
    make.add_argument("--measured-at", required=True, help="UTC time, ISO 8601")
    make.add_argument("--fixture", required=True, help="sha256 of the database the runs loaded")
    make.add_argument("--runner", required=True, help="name of the runner that measured them")
    make.add_argument("--load", required=True, help="1-minute load average before the runs")
    make.add_argument("--levels", default="1,16")
    make.add_argument("outputs", nargs="+", type=Path)
    check = commands.add_parser("check", help="compare the newest points with the ones before them")
    check.add_argument("--repo", required=True, help="owner/name")
    check.add_argument("--open-issue", metavar="RUN_URL", help="report an alarm as an issue naming this run")
    check.add_argument("--newest", type=Path, help="this run's point, which no finished run holds yet")
    gate = commands.add_parser("repin", help="fail when a newly pinned fixture gives lower goodput than the old one")
    gate.add_argument("--levels", default="1,16")
    gate.add_argument("--base-fixture", required=True, help="sha256 of the old pinned database")
    gate.add_argument("--head-fixture", required=True, help="sha256 of the new pinned database")
    gate.add_argument("--base", nargs="+", type=Path, required=True, help="harness outputs on the old database")
    gate.add_argument("--head", nargs="+", type=Path, required=True, help="harness outputs on the new database")
    args = parser.parse_args()

    if args.command == "repin":
        read = [[path.read_text(encoding="utf-8", errors="replace") for path in paths] for paths in (args.base, args.head)]
        rows = repin(*read, args.levels.split(","))
        print(f"base fixture {args.base_fixture}: {len(args.base)} runs; head fixture {args.head_fixture}: {len(args.head)} runs")
        for level, before, after, shift, worse in rows:
            print(f"{level} players: median goodput {before:g}/s on the base fixture, {after:g}/s on the head fixture "
                  f"({shift:+.1%}){' - more than ' + format(SHIFT, '.0%') + ' lower' if worse else ''}")
        if any(worse for *_, worse in rows):
            print(f"::error::The newly pinned fixture lowers goodput by more than {SHIFT:.0%}; "
                  f"the new pin would hide a slower world from the goodput alarm.")
            return 1
        return 0

    if args.command == "point":
        outputs = [path.read_text(encoding="utf-8", errors="replace") for path in args.outputs]
        levels = point(outputs, args.levels.split(","))
        # Other jobs share the CPUs; the load after each run is kept to judge the spread later.
        loads = [float(load) for output in outputs for load in LOAD_AFTER.findall(output)]
        print(json.dumps({"commit": args.commit, "measured_at": args.measured_at, "fixture": args.fixture,
                          "runner": args.runner,
                          "load": float(args.load), "load_after_runs": loads, "runs": len(outputs),
                          "levels": levels}, indent=1))
        return 0

    points = past_points(args.repo)
    if args.newest and args.newest.exists():  # absent when the machine was too busy to measure
        points.append(json.loads(args.newest.read_text(encoding="utf-8")))
    points = same_series(points)
    closed = last_closed(args.repo, LABEL)
    points = after_close(points, closed)
    if closed:
        print(f"comparing only points after the last alarm issue was closed at {closed:%Y-%m-%dT%H:%M:%SZ}")
    print(f"{len(points)} points on the newest fixture and runner")
    for title, level, field, _, unit in WATCHED:
        print(f"{title} ({unit.strip()}): {[round(p['levels'][level][field], 2) for p in points if level in p['levels']]}")
    reasons = findings(points)
    for reason in reasons:
        print(reason)
    if not reasons or not args.open_issue:
        return 1 if reasons else 0
    if api(f"repos/{args.repo}/issues?state=open&labels={LABEL}&per_page=1"):
        print("An alarm issue is already open; not opening another.")
    else:
        opened = api(f"repos/{args.repo}/issues", post=issue(reasons, args.repo, args.open_issue))
        print("Opened", opened["html_url"])
        investigate(args.repo, opened["number"])
    return 0


if __name__ == "__main__":
    sys.exit(main())
