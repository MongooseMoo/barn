#!/usr/bin/env python3
"""Measure how many correct web pages a second Barn serves from Mongoose's $httpd.

    python scripts/bench_httpd.py cluster --node node2
    python scripts/bench_httpd.py cluster --node node2 --base ../barn-master
    python scripts/bench_httpd.py cluster --node node2 --runs 1 --diagnose

`cluster` builds this checkout for Linux, sends it to the server cluster, runs it
there as one Slurm job, brings the results back and prints them. With --base it
also builds a second checkout and takes turns between the two, so both meet the
same machine. --head-edits tries a change to the game: a JSON list of [old, new]
texts, each found once in the verbs of the save, which head's copy gets.
--base-edits does the same to base's copy.

    python3 scripts/bench_httpd.py build --world-name NAME --out DIR
    python3 scripts/bench_httpd.py run --bin DIR --db WORLD --sound-db SOUND --out NEW_DIR

`build` and `run` are its two halves, for a machine that has the world itself,
such as a CI runner. `run` needs Linux.

Each run starts `barn serve` on the world, waits for $httpd's port, lets the world
settle, and asks for pages with 1, 16 and 64 clients (cmd/barn_httpload holds the
pages and what counts as correct). The server gets three quarters of the CPUs and
the clients the rest. The server's clock starts at the time of the save, or every
task that came due since would run at once and the load would depend on the day of
the run (rank_workload_time.clock_build). On the cluster the job has no network,
so the copy cannot reach anyone.

--diagnose counts conflicts, logs why tasks waited for a turn, and records Go and MOO
CPU profiles at the highest client count. That costs speed: do not compare its numbers with ordinary runs.

The world holds real players' data. report.json holds numbers only, but a run's
logs and profiles can name players: keep them private.
"""

import argparse
import calendar
import json
import os
from pathlib import Path
import re
import shlex
import shutil
import socket
import statistics
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.request

sys.path.insert(0, str(Path(__file__).resolve().parent))

ROOT = Path(__file__).resolve().parents[1]
HTTP = 7780  # $httpd.server_port
MAIN = 7777  # $network.port; $prod() asks whether #0 listens there
HEAD = "root@192.168.0.110"
SHARED = "/opt/cluster"


def pin(key):
    """A pinned file's name in the goodput workflow, so both benchmarks use the same world."""
    text = (ROOT / ".github" / "workflows" / "goodput-series.yml").read_text(encoding="utf-8")
    return re.search(rf"^  {key}: (\S+)$", text, re.M).group(1).rsplit("/", 1)[1]


def saved_at(name):
    """Unix seconds of a save, from the UTC time that ends its file name."""
    stamp = re.search(r"\d{4}-\d{2}-\d{2}T\d{4}$", name)
    if not stamp:
        raise SystemExit(f"{name} does not end in a time such as 2026-12-24T0412")
    return calendar.timegm(time.strptime(stamp.group(), "%Y-%m-%dT%H%M"))


def build(source, world, out):
    """Build barn from checkout source, its clock starting at the save, and this checkout's load generator."""
    from rank_workload_time import clock_build
    out.mkdir(parents=True)
    with tempfile.TemporaryDirectory(prefix="bench-httpd-") as scratch:
        go, env, overlay = clock_build(saved_at(world), Path(scratch))
        env.update(GOOS="linux", GOARCH="amd64", GOAMD64="v3", CGO_ENABLED="0")
        subprocess.run([go, "build", overlay, "-o", str(out / "barn"), "./cmd/barn"], cwd=source, env=env, check=True)
        subprocess.run([go, "build", "-o", str(out / "barn_httpload"), "./cmd/barn_httpload"], cwd=ROOT, env=env, check=True)


def get(url, timeout=30):
    with urllib.request.urlopen(url, timeout=timeout) as response:
        return response.read()


def wait_port(port, process, seconds):
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        if process.poll() is not None:
            raise RuntimeError(f"barn exited with {process.returncode} before it listened on {port}")
        try:
            with socket.create_connection(("127.0.0.1", port), 1):
                return
        except OSError:
            time.sleep(0.2)
    raise RuntimeError(f"nothing listened on {port} within {seconds} s")


def uncaught(log):
    """How many uncaught errors a run logged, and how many of them the world handled."""
    rows = [json.loads(line) for line in log.read_text(encoding="utf-8", errors="replace").splitlines()
            if '"uncaught exception"' in line]
    return {"all": len(rows), "handled": sum(bool(row.get("handled")) for row in rows)}


def edited(world, edits, target):
    """Copy a save with exact replacements in its verbs. Tasks asleep in the save hold
    their own copies of the code they run, earlier in the file; those stay as they are."""
    text = world.read_bytes()
    verbs = int(len(text) * 0.7)
    for number, (old, new) in enumerate(json.loads(edits.read_text(encoding="utf-8")), 1):
        old, new = old.encode(), new.encode()
        at = text.find(old, verbs)
        if at < 0 or text.find(old, at + 1) >= 0:
            raise SystemExit(f"edit {number} does not match exactly one place in the verbs: {old[:200]!r}")
        text = text[:at] + new + text[at + len(old):]
    target.write_bytes(text)
    return target


def cpu_seconds(pid):
    """Seconds the threads of a process ran, and seconds they were ready but waited for a CPU."""
    ran = waited = 0
    for stat in Path(f"/proc/{pid}/task").glob("*/schedstat"):
        try:
            now = stat.read_text().split()
        except OSError:  # the thread ended
            continue
        ran, waited = ran + int(now[0]), waited + int(now[1])
    return ran / 1e9, waited / 1e9


def on(cpus):
    return lambda: os.sched_setaffinity(0, cpus)


def measure(binaries, world, out, args):
    """One run on the world; returns {clients: barn_httpload's result} and the uncaught errors."""
    (out / "files" / "sqlite").mkdir(parents=True)
    (out / "files" / "users").mkdir()
    (out / "world.db").symlink_to(world)  # barn reads --db and writes beside it
    shutil.copyfile(args.sound_db, out / "files" / "sqlite" / "sound.sqlite")
    config = (args.profiles / "mongoose-outbound-off.conf").read_text(encoding="utf-8")
    (out / "barn.conf").write_text(config + ("CONFLICT_CENSUS = 1\n" if args.diagnose else ""), encoding="utf-8")
    command = [str(binaries / "barn"), "serve", "--db", "world.db", "--config", "barn.conf", "--port", str(MAIN),
               "--no-outbound", "--loopback-moo-listeners", "--checkpoint-interval", "0", "--operator-addr", "off"] + ["--log-level", "debug"] * args.diagnose
    env = os.environ | ({"BARN_RUNTIME_DIAGNOSTICS": "1"} if args.diagnose else {})
    cpus = sorted(os.sched_getaffinity(0))
    split = max(1, len(cpus) * 3 // 4)
    server, clients = cpus[:split], cpus[split:] or cpus
    results = {}
    stop = threading.Event()
    with (out / "server.log").open("wb") as log:
        process = subprocess.Popen(command, cwd=out, stdin=subprocess.DEVNULL, stdout=log, stderr=log, env=env,
                                   preexec_fn=on(server))
        try:
            wait_port(HTTP, process, 90)
            time.sleep(args.settle)
            debug = "http://" + (out / "logs" / "debug.addr").read_text().strip()
            if args.stacks:
                threading.Thread(target=record_stacks, args=(debug, out / "stacks", stop), daemon=True).start()
            for level in args.clients:
                diagnose = args.diagnose and level == max(args.clients)
                if diagnose:
                    (out / "census-before.json").write_bytes(get(debug + "/debug/conflict-census"))
                before = cpu_seconds(process.pid)
                load = subprocess.Popen([str(binaries / "barn_httpload"), "--url", f"http://127.0.0.1:{HTTP}",
                                         "--clients", str(level), "--warmup", f"{args.warmup}s", "--measure", f"{args.measure}s"],
                                        stdout=subprocess.PIPE, text=True, preexec_fn=on(clients))
                if diagnose:  # one profile after the other, both inside the measured time
                    time.sleep(args.warmup)
                    half = max(1, args.measure // 2)
                    for number in range(8):
                        (out / f"vars-{number}.json").write_bytes(get(debug + "/debug/vars"))
                        (out / f"goroutines-{number}.txt").write_bytes(get(debug + "/debug/pprof/goroutine?debug=2"))
                        time.sleep(0.25)
                    (out / "cpu.pprof").write_bytes(get(f"{debug}/debug/pprof/profile?seconds={half}", half + 60))
                    (out / "moo.pprof").write_bytes(get(f"{debug}/debug/pprof/moo?seconds={half}", half + 60))
                text, _ = load.communicate(timeout=args.warmup + args.measure + 90)
                if load.returncode:
                    raise RuntimeError(f"barn_httpload exited with {load.returncode}")
                results[str(level)] = json.loads(text)
                ran, waited = (now - then for now, then in zip(cpu_seconds(process.pid), before))
                results[str(level)] |= {"server_cpu_s": round(ran, 1), "server_cpu_wait_s": round(waited, 1)}
                try:
                    (out / f"pauses-{level}.json").write_bytes(get(debug + "/debug/pauses"))
                except urllib.error.HTTPError:
                    pass  # a side from before the report existed
                if diagnose:
                    (out / "census-after.json").write_bytes(get(debug + "/debug/conflict-census"))
                    (out / "vars.json").write_bytes(get(debug + "/debug/vars"))
                    (out / "timelines.json").write_bytes(get(debug + "/debug/task-timelines"))
        finally:
            stop.set()
            process.kill()  # the world it wrote is thrown away, so there is nothing to save
            process.wait()
            (out / "world.db").unlink()
            shutil.rmtree(out / "files")
    results["uncaught"] = uncaught(out / "logs" / "latest.jsonl")
    (out / "result.json").write_text(json.dumps(results, indent=1), encoding="utf-8")
    return results


def record_stacks(url, folder, stop):
    """Save what every goroutine does, every two seconds: a server that freezes logs nothing."""
    folder.mkdir()
    while not stop.wait(2):
        name = time.strftime("%H%M%S")
        try:
            (folder / f"{name}.txt").write_bytes(get(url + "/debug/pprof/goroutine?debug=2", 60))
        except OSError as error:
            (folder / f"{name}.error").write_text(str(error), encoding="utf-8")


def point(runs, levels):
    """Medians over the runs of one side, in the fields goodput_series.point uses."""
    medians = {}
    for level in map(str, levels):
        rows = [run[level] for run in runs]
        medians[level] = {field: statistics.median(row[field] for row in rows) for field in ("goodput", "p50_ms", "p99_ms")}
        for field in ("server_cpu_s", "server_cpu_wait_s"):
            medians[level][field] = statistics.median(row[field] for row in rows)
        medians[level]["failed"] = sum(row["failed"] for row in rows)
        medians[level]["goodput_runs"] = [row["goodput"] for row in rows]
    return medians


def sentences(points):
    """The result as plain sentences, one side and client count each."""
    lines = []
    for level in next(iter(points.values())):
        for side, levels in points.items():
            row = levels[level]
            lines.append(f"{side}, {level} clients: {row['goodput']:.0f} correct pages a second, p50 {row['p50_ms']:.1f} ms, "
                         f"p99 {row['p99_ms']:.1f} ms, {row['failed']} failed. "
                         f"The server ran {row['server_cpu_s']:.0f} CPU seconds and waited {row['server_cpu_wait_s']:.0f} for a CPU. "
                         f"Runs: {', '.join(f'{value:.0f}' for value in row['goodput_runs'])}.")
        if len(points) == 2 and points["base"][level]["goodput"]:
            lines.append(f"head serves {points['head'][level]['goodput'] / points['base'][level]['goodput']:.2f} times "
                         f"as many as base at {level} clients.")
    return "\n".join(lines)


def run(args):
    for name in ("bin", "profiles", "db", "sound_db", "out"):
        setattr(args, name, getattr(args, name).resolve())
    args.out.mkdir(parents=True)
    sides = [side for side in ("base", "head") if (args.bin / side).is_dir()]
    runs = {side: [] for side in sides}
    worlds = {side: args.db for side in sides}
    for side in sides:
        if (args.bin / side / "edits.json").exists():
            worlds[side] = edited(args.db, args.bin / side / "edits.json", args.db.with_name(f"edited-{side}-{args.db.name}"))
    for number in range(1, args.runs + 1):
        for side in sides if number % 2 else sides[::-1]:
            result = measure(args.bin / side, worlds[side], args.out / f"{side}-{number}", args)
            runs[side].append(result)
            print(f"{side} run {number}: " + ", ".join(f"{level} clients {result[str(level)]['goodput']:.0f}/s"
                                                       for level in args.clients), flush=True)
            for level in args.clients:
                for why, count in result[str(level)]["failures"].items():
                    print(f"    failed at {level} clients, {count} times: {why}", flush=True)
    points = {side: point(runs[side], args.clients) for side in sides}
    (args.out / "report.json").write_text(json.dumps({
        "world": args.db.name, "cpus": len(os.sched_getaffinity(0)), "diagnose": args.diagnose, "runs": args.runs,
        "sides": points}, indent=1), encoding="utf-8")
    print(sentences(points))
    return int(any(row["failed"] for levels in points.values() for row in levels.values()))


# The world copy goes on the node's own disk. The job's folder on the shared disk is temporary.
JOB = """#!/bin/bash
set -uo pipefail
scratch=/var/lib/barnrunner/{name}-$SLURM_JOB_ID
mkdir -p "$scratch" || exit
trap 'rm -rf -- "$scratch"' EXIT
cp {shared}/barn-fixtures/{world} {shared}/barn-fixtures/{sound} "$scratch/" || exit
{shared}/apptainer/bin/apptainer exec --containall --net --network none --bind "$scratch:/data,{work}:/work" \\
  {shared}/barn-runners/runner.sif python3 /work/scripts/{script} run --bin /work/bin --profiles /work/profiles \\
  --db /data/{world} --sound-db /data/{sound} --out /data/out {options}
status=$?
cp -r "$scratch/out" {work}/out || exit 1
exit $status
"""


def cluster(args):
    world, sound = args.world or pin("FIXTURE"), pin("SOUND_DB")
    # Absolute, because each side is built from its own checkout.
    out = (args.out or ROOT / ".tmp" / "bench-httpd" / time.strftime("%Y%m%dT%H%M%S")).resolve()
    stage = out / "stage"
    for side, source in (("base", args.base), ("head", args.head)):
        if source:
            print(f"building {side} from {source}", flush=True)
            build(source, world, stage / "bin" / side)
    if args.head_edits:
        shutil.copyfile(args.head_edits, stage / "bin" / "head" / "edits.json")
    if args.base_edits:
        if not args.base:
            raise SystemExit("--base-edits needs --base")
        shutil.copyfile(args.base_edits, stage / "bin" / "base" / "edits.json")
    (stage / "scripts").mkdir()
    shutil.copyfile(__file__, stage / "scripts" / "bench_httpd.py")
    options = shlex.join(["--runs", str(args.runs), "--clients", ",".join(map(str, args.clients)), "--settle", str(args.settle),
                          "--warmup", str(args.warmup), "--measure", str(args.measure)] + ["--diagnose"] * args.diagnose + ["--stacks"] * args.stacks)
    return cluster_job(args, out, world, sound, "bench_httpd.py", options)


def cluster_job(args, out, world, sound, script, options):
    """Run a staged benchmark against private fixtures in the isolated Slurm container."""
    stage = out / "stage"
    name = Path(script).stem.replace("_", "-")
    if not all(re.fullmatch(r"[\w.-]+", token) for token in (args.node, world, sound)):
        raise ValueError("expected a node and fixture file names")
    ssh = ["ssh", "-o", "BatchMode=yes", HEAD]
    shutil.copytree(ROOT / "profiles" / "barn", stage / "profiles")
    print(f"running on {args.node}", flush=True)
    work = subprocess.check_output([*ssh, f"mktemp -d {SHARED}/{name}-XXXXXXXX"], text=True).strip()
    if not re.fullmatch(rf"{SHARED}/{name}-[a-zA-Z0-9]+", work):
        raise RuntimeError("unexpected cluster staging path")
    try:
        (stage / "job.sh").write_bytes(JOB.format(work=work, world=world, sound=sound, shared=SHARED,
                                                 name=name, script=script, options=options).encode())
        with subprocess.Popen(["tar", "-C", str(stage), "-cf", "-", "."], stdout=subprocess.PIPE) as packed:
            subprocess.run([*ssh, f"tar -C {work} --no-same-owner -xf - && chmod -R u+rwX,go= {work} && "
                                  f"chmod +x {work}/bin/*/barn* && chown -R barnrunner:barnrunner {work}"],
                           stdin=packed.stdout, check=True)
        if packed.returncode:
            raise RuntimeError("could not pack benchmark inputs")
        status = subprocess.run([*ssh, f"sbatch --wait --quiet -J {name} -p fuzz -w {args.node} -c {args.cpus} --no-requeue "
                                       f"--uid=barnrunner --gid=barnrunner -D {work} -o {work}/job.log {work}/job.sh; "
                                       f"status=$?; cat {work}/job.log; exit $status"]).returncode
        with (out / "out.tar").open("wb") as archive:
            subprocess.run([*ssh, f"cd {work} && mkdir -p out && tar -cf - out"], stdout=archive, check=True)
        subprocess.run(["tar", "-xf", "out.tar"], cwd=out, check=True)
        (out / "out.tar").unlink()
    finally:
        subprocess.run([*ssh, f"rm -rf -- {work}"], check=True)
    shutil.rmtree(stage)
    print(f"results: {out / 'out'}")
    return status


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    commands = parser.add_subparsers(dest="command", required=True)
    settings = argparse.ArgumentParser(add_help=False)
    settings.add_argument("--runs", type=int, default=3)
    settings.add_argument("--clients", type=lambda text: tuple(map(int, text.split(","))), default=(1, 16, 64))
    settings.add_argument("--settle", type=int, default=240, help="seconds the world runs before the first request; its start-up work slows every page")
    settings.add_argument("--warmup", type=int, default=2, help="seconds of requests not counted, per client count")
    settings.add_argument("--measure", type=int, default=10, help="seconds counted, per client count")
    settings.add_argument("--diagnose", action="store_true", help="also record the conflict census and CPU profiles")
    settings.add_argument("--stacks", action="store_true", help="also save every goroutine's stack every two seconds")
    made = commands.add_parser("build", help="build this checkout for `run`")
    made.add_argument("--world-name", required=True, help="file name of the world, which ends in its time")
    made.add_argument("--out", type=Path, required=True)
    here = commands.add_parser("run", parents=[settings], help="measure on this Linux machine")
    here.add_argument("--bin", type=Path, required=True, help="folder from `build`")
    here.add_argument("--profiles", type=Path, default=ROOT / "profiles" / "barn")
    here.add_argument("--db", type=Path, required=True)
    here.add_argument("--sound-db", type=Path, required=True)
    here.add_argument("--out", type=Path, required=True)
    there = commands.add_parser("cluster", parents=[settings], help="build here, measure on the server cluster")
    there.add_argument("--node", required=True)
    there.add_argument("--cpus", type=int, default=16)
    there.add_argument("--world", help="name of a save among the cluster's fixtures, instead of the pinned one")
    there.add_argument("--base", type=Path, help="another checkout to compare with")
    there.add_argument("--head", type=Path, default=ROOT, help="the checkout to measure, this one by default")
    there.add_argument("--head-edits", type=Path, help="JSON list of [old, new] texts to replace in head's copy of the game")
    there.add_argument("--base-edits", type=Path, help="the same for base's copy")
    there.add_argument("--out", type=Path)
    args = parser.parse_args()
    if args.command == "build":
        build(ROOT, args.world_name, args.out / "head")
        return 0
    return run(args) if args.command == "run" else cluster(args)


if __name__ == "__main__":
    sys.exit(main())
