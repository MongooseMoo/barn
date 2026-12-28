#!/usr/bin/env python3
"""Rank where the real workload's CPU time goes, in one command.

    python3 scripts/rank_workload_time.py --db /data/world.db --sound-db /data/sound.sqlite --out /new-evidence

Builds the workload harness (engine/mongoose_real_bench_test.go) with and without
the opprofile tag, runs it four times in a row at 1 and 16 players, and writes
one ranking per player level:

    plain     the ordinary build, to show what the tagging costs
    op1, op2  Go CPU samples that name the running MOO instruction, added together
    count     how often each instruction ran

Needs Linux and Go, on a machine or inside a Slurm job. The databases are only
read. A ranking describes the game as of the save, so use a fresh one. Each run's
wall clock starts at the save's time, or everything that came due since the save
would run at once. That is the file's modification time unless --clock-start is
given; a plain copy loses it. The output folder must be new, and holds verb source
and player data, so keep it private. Stops at the first run that fails or has a
failed command.
"""

import argparse
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

sys.path.insert(0, str(Path(__file__).resolve().parent))
from goodput_series import run_results  # noqa: E402

ROOT = Path(__file__).resolve().parents[1]
LEVELS = ("1", "16")
RUNS = ("plain", "op1", "op2", "count")


NOW = "\tsec, nsec, mono := runtimeNow()\n"  # in time.Now


def clock_build(start, folder):
    """The go command, its environment and the overlay option for programs whose
    time.Now counts from start (Unix seconds) when they start. Files go in folder."""
    found = subprocess.run(["go", "env", "-json", "GOROOT", "GOMODCACHE"], cwd=ROOT, check=True, stdout=subprocess.PIPE, text=True)
    where = json.loads(found.stdout)
    goroot, env = Path(where["GOROOT"]), dict(os.environ)
    if Path(where["GOMODCACHE"]) in goroot.parents:
        # Go downloaded this toolchain itself, and refuses overlays inside its
        # module cache. Reach the same files by a path outside it.
        link = folder / "goroot"
        link.symlink_to(goroot, target_is_directory=True)
        goroot = link
        env.update(GOROOT=str(goroot), GOTOOLCHAIN="local")
    source = goroot / "src" / "time" / "time.go"
    text = source.read_text(encoding="utf-8")
    if text.count(NOW) != 1:
        raise SystemExit(f"cannot set the clock: {source} does not have the expected line {NOW.strip()!r} exactly once")
    patched, shift, overlay = folder / "time.go", folder / "clock_shift.go", folder / "overlay.json"
    patched.write_text(text.replace(NOW, NOW + "\tsec += clockShift\n"), encoding="utf-8")
    shift.write_text("package time\n\nvar clockShift = func() int64 {\n\tsec, _, _ := runtimeNow()\n"
                     f"\treturn {start} - sec\n}}()\n", encoding="utf-8")
    overlay.write_text(json.dumps({"Replace": {str(source): str(patched), str(source.with_name(shift.name)): str(shift)}}),
                       encoding="utf-8")
    return str(goroot / "bin" / "go"), env, f"-overlay={overlay}"


def utc(seconds):
    return f"{datetime.fromtimestamp(seconds, timezone.utc):%Y-%m-%d %H:%M:%S} UTC"


def settings(run, db, sound_db, out, measure):
    """The harness's environment for one run; nothing is taken over from the caller's BARN_MONGOOSE_*."""
    env = {name: value for name, value in os.environ.items() if not name.startswith("BARN_MONGOOSE_")}
    # Warm-up and collection target are the goodput series' (.github/workflows/goodput-series.yml).
    env.update(BARN_MONGOOSE_BENCH="1", BARN_MONGOOSE_DB=str(db), BARN_MONGOOSE_SOUND_DB=str(sound_db),
               BARN_MONGOOSE_PLAYERS=",".join(LEVELS), BARN_MONGOOSE_WARMUP="5s",
               BARN_MONGOOSE_MEASURE=measure, BARN_MONGOOSE_GOGC="400")
    if run != "plain":
        env["BARN_MONGOOSE_OPPROFILE"] = str(out / run)
    if run == "count":
        env["BARN_MONGOOSE_OPCOUNT"] = "1"
    return env


def problem(status, results):
    """Why a run cannot be used, or None."""
    failed = [f"{results[level]['failed']} commands failed at {level} players"
              for level in LEVELS if level in results and results[level]["failed"]]
    failed += [f"no result for {level} players" for level in LEVELS if level not in results]
    if status:
        failed.append(f"the harness exited with {status}")
    return ", ".join(failed) or None


def measure(run, binary, env, out):
    """Run the harness once in a scratch checkout, since it writes beside its working directory."""
    output = out / f"{run}.txt"
    with tempfile.TemporaryDirectory(prefix="rank-workload-") as scratch:
        engine = Path(scratch, "engine")
        engine.mkdir()
        shutil.copytree(ROOT / "profiles", Path(scratch, "profiles"))
        with output.open("w", encoding="utf-8") as log:
            status = subprocess.run([str(binary), "-test.run", "^TestMongooseRealWorkload$", "-test.v", "-test.timeout", "20m"],
                                    cwd=engine, env=env, stdout=log, stderr=subprocess.STDOUT).returncode
    results = run_results(output.read_text(encoding="utf-8", errors="replace"))
    for level, result in results.items():
        print(f"{run}: players={level} goodput={result['goodput']:.0f}/s failed={result['failed']}", flush=True)
    why = problem(status, results)
    if why:
        raise SystemExit(f"{run} run failed: {why}. No ranking was made. Its output is in {output}")


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--db", type=Path, required=True, help="world database")
    parser.add_argument("--sound-db", type=Path, required=True, help="sound database")
    parser.add_argument("--out", type=Path, required=True, help="new folder for the recordings and rankings")
    parser.add_argument("--measure", default="30s",
                        help="measured time per player level (default 30s; at 60s the workload outruns a queue limit and commands fail)")
    parser.add_argument("--clock-start", type=int, metavar="UNIX_SECONDS",
                        help="time the save was made (default: its modification time)")
    args = parser.parse_args()
    db, sound_db, out = args.db.resolve(), args.sound_db.resolve(), args.out.resolve()
    for path in (db, sound_db):
        if not path.is_file():
            parser.error(f"{path} is not a file")
    os.umask(0o077)
    try:
        out.mkdir(parents=True)
    except FileExistsError:
        parser.error(f"{out} already exists")

    modified = int(db.stat().st_mtime)
    start = modified if args.clock_start is None else args.clock_start
    save = f"save: {db.name}, modified {utc(modified)}; clock starts at {utc(start)} ({start})"
    print(save, flush=True)
    print("building", flush=True)
    plain, tagged, hotspots = out / "engine.test", out / "engine-op.test", out / "barn_hotspots"
    (out / "clock").mkdir()
    go, env, overlay = clock_build(start, out / "clock")
    for command in ([go, "test", "-c", overlay, "-o", str(plain), "./engine"],
                    [go, "test", "-c", overlay, "-tags", "opprofile", "-o", str(tagged), "./engine"],
                    [go, "build", "-o", str(hotspots), "./cmd/barn_hotspots"]):
        if subprocess.run(command, cwd=ROOT, env=env).returncode:
            raise SystemExit(f"build failed: {' '.join(command)}")

    for run in RUNS:
        measure(run, plain if run == "plain" else tagged, settings(run, db, sound_db, out, args.measure), out)

    for level in LEVELS:
        ranking = out / f"ranking-players{level}.txt"
        with ranking.open("w", encoding="utf-8") as file:
            print(save, file=file, flush=True)
            subprocess.run([str(hotspots), "--counts", str(out / f"count-players{level}.programs.jsonl"),
                            *(str(out / f"{run}-players{level}") for run in RUNS if run.startswith("op"))], stdout=file, check=True)
        print(f"ranking: {ranking}")


if __name__ == "__main__":
    main()
