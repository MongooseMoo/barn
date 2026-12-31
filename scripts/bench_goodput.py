"""Measure the Goodput series workload on Linux/WSL or the server cluster.

  python3 scripts/bench_goodput.py local --base ../barn-master
  python scripts/bench_goodput.py cluster --node node2 --base ../barn-master --levels 16

Each side is a checkout. The default head is this checkout. Private harness logs
and numeric results go under .tmp/bench-goodput or a new --out directory.
"""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import time

from goodput_series import point, run_results

ROOT = Path(__file__).resolve().parents[1]


def digest(path):
    sha = hashlib.sha256()
    with path.open("rb") as f:
        for block in iter(lambda: f.read(1024 * 1024), b""):
            sha.update(block)
    return sha.hexdigest()


def revision(source):
    # Linux Git treats a Windows worktree's drive letter as a relative path.
    link = source / ".git"
    git = "git"
    if sys.platform == "linux" and link.is_file() and re.match(rb"gitdir: [A-Za-z]:[/\\]", link.read_bytes()):
        git = "git.exe"
    head = subprocess.check_output([git, "rev-parse", "HEAD"], cwd=source, text=True).strip()
    changes = subprocess.check_output([git, "status", "--porcelain", "--untracked-files=normal"], cwd=source)
    return head + "-dirty" if changes else head


def series(args):
    from distribute_fixture import PIN_FILE, parse_pin

    workflow = (ROOT / PIN_FILE).read_text(encoding="utf-8")
    pins = [parse_pin(workflow, key) for key in ("FIXTURE", "SOUND_DB")]
    settings = dict(re.findall(r"^  (RUNS|LEVELS|BARN_MONGOOSE_\w+): +'?([^'\s]+)'? *$", workflow, re.M))
    runs, levels = int(settings.pop("RUNS")), settings.pop("LEVELS")
    if args.runs is None:
        args.runs = runs
    if args.levels is None:
        args.levels = levels
    if args.diagnose:
        settings.update(BARN_MONGOOSE_STALE_READS="1", BARN_MONGOOSE_TURNS="1")
    return pins, settings


def build(args, stage, pins, settings):
    builds = {}
    for side, source in (("base", args.base), ("head", args.head)):
        if source is None:
            continue
        print(f"Building {side} from {source}", flush=True)
        rev = revision(source)
        binary = stage / "bin" / side / "barn.test"
        binary.parent.mkdir(parents=True)
        env = dict(os.environ, GOOS="linux", GOARCH="amd64", CGO_ENABLED="0")
        subprocess.run(["go", "test", "-c", "-o", str(binary), "./engine"], cwd=source, env=env, check=True)
        if rev != revision(source):
            raise RuntimeError(f"{source} changed revision or working tree status during the build")
        builds[side] = dict(revision=rev, sha256=digest(binary))
    config = dict(builds=builds, settings=settings, levels=args.levels.split(","), runs=args.runs,
                  hashes=[sha for _, sha in pins])
    (stage / "bin" / "config.json").write_text(json.dumps(config, indent=2))
    return [Path(path) for path, _ in pins]


def sample(binary, profiles, env, log):
    with tempfile.TemporaryDirectory() as scratch, log.open("xb") as f:
        engine = Path(scratch) / "engine"
        engine.mkdir()
        shutil.copytree(profiles, engine.parent / "profiles" / "barn")
        status = subprocess.run([binary, "-test.run", "^TestMongooseRealWorkload$", "-test.v",
                                 "-test.timeout", "20m"], cwd=engine, env=env, stdout=f, stderr=f).returncode
    return status, log.read_text(errors="replace")


def run(bin_dir, profiles, db, sound, out):
    config = json.loads((bin_dir / "config.json").read_text())
    out.mkdir(mode=0o700, parents=True)
    if [digest(db), digest(sound)] != config["hashes"]:
        raise ValueError("fixture or sound catalog differs from the Goodput pin")
    levels = config["levels"]
    env = {k: v for k, v in os.environ.items() if not k.startswith("BARN_MONGOOSE_")}
    env.update(config["settings"], BARN_MONGOOSE_DB=str(db), BARN_MONGOOSE_SOUND_DB=str(sound),
               BARN_MONGOOSE_PLAYERS=",".join(levels))
    sides = list(config["builds"])
    outputs = {side: [] for side in sides}
    report = dict(config, samples=[])
    for number in range(1, config["runs"] + 1):
        for side in sides if number % 2 else sides[::-1]:
            log = out / f"{side}-{number}.txt"
            status, text = sample(bin_dir / side / "barn.test", profiles, env, log)
            rows = run_results(text)
            valid = status == 0 and list(rows) == levels and not any(row["failed"] for row in rows.values())
            report["samples"].append(dict(side=side, run=number, status=status, valid=valid, results=rows))
            (out / "results.json").write_text(json.dumps(report, indent=2))
            print(f"{side} {number} {'OK' if valid else 'INVALID'} {json.dumps(rows)}", flush=True)
            if valid:
                outputs[side].append(text)
    if any(len(samples) != config["runs"] for samples in outputs.values()):
        print("Incomplete comparison. See the individual logs and results.json.")
        return 1
    medians = {side: point(samples, levels) for side, samples in outputs.items()}
    report["medians"] = medians
    for level in levels:
        for side in sides:
            row = medians[side][level]
            print(f"{side} {level} players median {row['goodput']:g}/s, p99 {row['p99_ms']:g} ms, "
                  f"p99.9 {row['p999_ms']:g} ms, overdue deliveries {row.get('overdue', 'unknown')}, "
                  f"sweep service {row.get('sweep_ms', 'unknown')} ms, "
                  f"stopped {row.get('sweep_stopped_ms', 'unknown')} ms")
        if "base" in medians and medians["base"][level]["goodput"]:
            ratio = medians["head"][level]["goodput"] / medians["base"][level]["goodput"]
            print(f"{level} players goodput change {ratio-1:+.1%}")
    (out / "results.json").write_text(json.dumps(report, indent=2))
    return 0


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    commands = parser.add_subparsers(dest="command", required=True)
    for mode in ("local", "cluster"):
        sub = commands.add_parser(mode)
        sub.add_argument("--base", type=Path)
        sub.add_argument("--head", type=Path, default=ROOT)
        sub.add_argument("--runs", type=int, help="rounds per build (default from the Goodput workflow)")
        sub.add_argument("--levels", help="player counts in order (default from the Goodput workflow)")
        sub.add_argument("--diagnose", action="store_true", help="record task timelines, stale reads and scheduler turns")
        sub.add_argument("--out", type=Path)
        if mode == "cluster":
            sub.add_argument("--node", required=True)
            sub.add_argument("--cpus", type=int, default=16)
    staged = commands.add_parser("run", help="run a staged cluster job")
    for name in ("bin", "profiles", "db", "sound-db", "out"):
        staged.add_argument("--" + name, type=Path, required=True)
    args = parser.parse_args()
    if args.command == "run":
        return run(args.bin, args.profiles, args.db, args.sound_db, args.out)
    pins, settings = series(args)
    if args.runs < 1 or not re.fullmatch(r"[1-9]\d*(,[1-9]\d*)*", args.levels):
        parser.error("supply positive runs and comma-separated player counts")
    levels = args.levels.split(",")
    if len(set(levels)) != len(levels):
        parser.error("player counts must be distinct")
    out = (args.out or ROOT / ".tmp" / "bench-goodput" / time.strftime("%Y%m%dT%H%M%S")).resolve()
    out.mkdir(mode=0o700, parents=True)
    print(f"Results in {out / 'out'}", flush=True)
    if args.command == "local":
        with tempfile.TemporaryDirectory() as temp:
            stage = Path(temp)
            db, sound = build(args, stage, pins, settings)
            return run(stage / "bin", ROOT / "profiles" / "barn", db, sound, out / "out")
    from bench_httpd import cluster_job

    stage = out / "stage"
    db, sound = build(args, stage, pins, settings)
    (stage / "scripts").mkdir()
    for name in ("bench_goodput.py", "goodput_series.py", "conformance_suite_alarm.py"):
        shutil.copyfile(ROOT / "scripts" / name, stage / "scripts" / name)
    return cluster_job(args, out, db.name, sound.name, "bench_goodput.py", "")


if __name__ == "__main__":
    sys.exit(main())
