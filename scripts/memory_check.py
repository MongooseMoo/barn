"""Bounded leak evidence for owned Jepsen generations and native corpus replay."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import time
import urllib.request

from fuzz_retention import native_corpus

ROOT = Path(__file__).resolve().parents[1]
# The replay binary is a cold build that grows with Barn; it is not replay work,
# so it has its own limit and the --seconds replay budget starts after it.
BUILD_TIMEOUT_SECONDS = 300


def leak_count(text):
    match = re.search(r"^goroutineleak profile: total (\d+)$", text, re.M)
    if not match:
        raise ValueError("missing native goroutineleak profile header")
    return int(match[1])


def test_process_findings(directory):
    """Check captures independently of Go exit status, including fault runs."""
    findings = []
    processes = sorted(directory.glob("process-*"))
    if not processes:
        return ["incomplete memory evidence: no test process captures"]
    for process in processes:
        for boundary in ("before", "after"):
            try:
                sample = json.loads((process / boundary / "sample.json").read_text())
                count = sample["leaked_goroutines"]
                if type(count) is not int or count < 0:
                    raise ValueError("invalid leaked_goroutines")
                if count:
                    findings.append(f"{process.name}/{boundary}: {count} native goroutine leaks")
            except (OSError, ValueError, KeyError, TypeError) as error:
                findings.append(f"{process.name}/{boundary}: incomplete memory evidence: {error}")
    return findings


def runner_cgroup(membership, root=Path("/sys/fs/cgroup")):
    lines = membership.read_text().splitlines()
    group = next(line[3:] for line in lines if line.startswith("0::"))
    root = root.resolve()
    path = (root / group.lstrip("/")).resolve()
    if not path.is_relative_to(root):
        raise ValueError("cgroup path escapes mount")
    return path


def runner_context(directory, membership):
    """Shared-runner context only; never attribute these deltas to an input."""
    directory.mkdir(parents=True, exist_ok=True)
    result = {"runner_scope": "shared cgroup/tmpfs; not attributable to one PID or input"}
    try:
        path = runner_cgroup(membership)
        for name in ("memory.events", "memory.stat", "memory.current"):
            (directory / name).write_bytes((path / name).read_bytes())
    except (OSError, ValueError, StopIteration) as error:
        result["runner_error"] = str(error)
    try:
        fs = os.statvfs("/dev/shm")
        result["tmpfs_used_bytes"] = (fs.f_blocks - fs.f_bfree) * fs.f_frsize
    except (OSError, AttributeError) as error:
        result["tmpfs_error"] = str(error)
    return result


def observe_runner_memory(command, output, membership=Path("/proc/self/cgroup"),
                          root=Path("/sys/fs/cgroup"), interval=5):
    """Keep bounded shared-runner resource and scheduling evidence."""
    evidence = {"scope": "shared runner cgroup; no attribution to a PID or input",
                "interval_seconds": interval}
    try:
        group = runner_cgroup(membership, root)
        evidence["cgroup"] = str(group.relative_to(root.resolve()))
    except (OSError, ValueError, StopIteration) as error:
        group = None
        evidence["cgroup_error"] = str(error) or "no cgroup v2 membership"

    def sample():
        observed = {"monotonic_ns": time.monotonic_ns(), "unix_time_ns": time.time_ns(), "errors": {}}
        if group is not None:
            for name in (
                "memory.current", "memory.max", "memory.events", "memory.stat",
                "cpu.stat", "cpu.pressure", "memory.pressure", "io.pressure",
            ):
                try:
                    value = (group / name).read_text().strip()
                    observed[name] = int(value) if name == "memory.current" else value
                except (OSError, ValueError) as error:
                    observed["errors"][name] = str(error)
        return observed

    def save():
        try:
            temporary = output.with_suffix(".tmp")
            temporary.write_text(json.dumps(evidence, indent=2) + "\n")
            temporary.replace(output)
        except OSError as error:
            print(f"::warning::Runner evidence unavailable: {error}", file=sys.stderr)

    evidence["before"] = evidence["highest_sample"] = sample()
    previous = evidence["before"]
    evidence["longest_sample_gap"] = {"elapsed_ns": 0}

    def next_sample():
        nonlocal previous
        observed = sample()
        elapsed = observed["monotonic_ns"] - previous["monotonic_ns"]
        if elapsed > evidence["longest_sample_gap"]["elapsed_ns"]:
            evidence["longest_sample_gap"] = {
                "elapsed_ns": elapsed,
                "from_unix_time_ns": previous["unix_time_ns"],
                "to_unix_time_ns": observed["unix_time_ns"],
            }
        previous = observed
        return observed

    save()
    try:
        child = subprocess.Popen(command)
    except OSError as error:
        status = 127 if isinstance(error, FileNotFoundError) else 126
        evidence["launch_error"] = str(error)
        print(error, file=sys.stderr)
    else:
        with child as process:
            while True:
                try:
                    status = process.wait(timeout=interval)
                    break
                except subprocess.TimeoutExpired:
                    observed = next_sample()
                    if observed.get("memory.current", -1) > evidence["highest_sample"].get("memory.current", -1):
                        evidence["highest_sample"] = observed
                        save()
    evidence["after"] = next_sample()
    evidence["exit_code"] = status if status >= 0 else 128 - status
    save()
    return evidence["exit_code"]


def capture_owned(server, directory):
    """Capture only the verified managed PID. Never query a SIGSTOPped server."""
    directory.mkdir(parents=True, exist_ok=False)
    server.verify_owned()
    pid = server.proc.pid
    result = {"pid": pid, "start_ticks": server.start_ticks, "monotonic_ns": time.monotonic_ns(),
              "paused": server.paused, "errors": [], "leaked_goroutines": None}
    proc = Path("/proc") / str(pid)
    for name in ("status", "smaps_rollup", "cgroup"):
        try:
            (directory / name).write_bytes((proc / name).read_bytes())
        except OSError as error:
            result["errors"].append(f"{name}: {error}")
    try:
        result["fds"] = len(list((proc / "fd").iterdir()))
    except OSError as error:
        result["errors"].append(f"fds: {error}")
    result.update(runner_context(directory, proc / "cgroup"))
    if not server.paused:
        address = (server.identity.get("endpoints") or {}).get("debug")
        # OwnedBarnServer validates that this endpoint is private loopback.
        for name, route in (("goroutineleak.txt", "pprof/goroutineleak?debug=1"),
                            ("heap.pprof", "pprof/heap?gc=1"),
                            ("goroutines.txt", "pprof/goroutine?debug=2"), ("vars.json", "vars")):
            try:
                if not address:
                    raise ValueError("owned debug address is missing")
                with urllib.request.urlopen(f"http://{address}/debug/{route}", timeout=10) as response:
                    with (directory / name).open("wb") as stream:
                        shutil.copyfileobj(response, stream)
            except (OSError, ValueError) as error:
                result["errors"].append(f"{name}: {error}")
        try:
            result["leaked_goroutines"] = leak_count((directory / "goroutineleak.txt").read_text())
        except (OSError, ValueError) as error:
            result["errors"].append(str(error))
    server.verify_owned()
    (directory / "sample.json").write_text(json.dumps(result, indent=2) + "\n")
    return result


def generation_findings(inputs, lifecycle, enabled):
    """Keep leak and incomplete verdicts separate from isolation/recovery."""
    rows = [row for row in lifecycle if row.get("event") == "memory"]
    leaks, errors = [], []
    if enabled:
        admitted = {row["generation"] for row in lifecycle if row.get("event") == "admit"}
        captured = {row["generation"] for row in rows if row.get("boundary") == "admitted"}
        errors.extend(f"generation {generation}: missing admitted memory capture" for generation in admitted - captured)
    for row in rows:
        where = f"generation {row['generation']} {row['boundary']}"
        try:
            path = inputs / row["path"]
            if not path.resolve().is_relative_to(inputs.resolve()):
                raise ValueError("memory artifact path escapes evidence directory")
            sample = json.loads((path / "sample.json").read_text())
            if sample["pid"] != row["pid"] or sample["start_ticks"] != row["start_ticks"]:
                raise ValueError("memory capture process identity mismatch")
            errors.extend(f"{where}: {error}" for error in sample["errors"])
            if not sample["paused"]:
                count = leak_count((path / "goroutineleak.txt").read_text())
                if count != sample["leaked_goroutines"]:
                    raise ValueError("profile and sample leak counts differ")
                if count:
                    leaks.append(f"{where}: {count} native goroutine leaks; {row['path']}")
        except (OSError, KeyError, ValueError, TypeError) as error:
            errors.append(f"{where}: incomplete memory capture: {error}")
    return {"captures": len(rows), "leaks": leaks, "errors": errors}


def replay_attempt(binary, source, directory, timeout):
    directory.mkdir()
    environment = dict(os.environ, BARN_LEAK_INPUT=str(source.resolve()),
                       BARN_LEAK_OUTPUT=str(directory.resolve()))
    command = [str(binary.resolve()), "-test.run=^TestMemorySourceReplay$", "-test.count=1",
               "-test.v", "-test.timeout=20s"]
    attempt = {"verdict": "incomplete", "evidence": str(directory)}
    log_path = directory / "go.log"
    try:
        with log_path.open("w") as log:
            attempt["exit_code"] = subprocess.run(command, cwd=ROOT / "vm", env=environment, stdout=log,
                                                  stderr=subprocess.STDOUT, timeout=timeout, check=False).returncode
        result = json.loads((directory / "replay.json").read_text())
        output = log_path.read_text(errors="replace")
        verdict = result["verdict"]
        expected = {"healthy": (0, "PASS"), "leak": (1, "FAIL"),
                    "heap-candidate": (1, "FAIL"), "skipped": (0, "SKIP")}.get(verdict)
        code = attempt["exit_code"]
        if expected is None or code != expected[0] or not any(
            line.startswith(f"--- {expected[1]}: TestMemorySourceReplay (") for line in output.splitlines()
        ):
            raise ValueError(f"incomplete test: exit={code}, verdict={verdict}")
        attempt.update(verdict=verdict, result=result)
    except (OSError, ValueError, KeyError, TypeError, subprocess.TimeoutExpired) as error:
        attempt["error"] = str(error)
        try:
            attempt["log_tail"] = log_path.read_text(errors="replace")[-2000:]
        except OSError as log_error:
            attempt["log_error"] = str(log_error)
    return attempt


def replay(args):
    args.output = args.output.resolve()
    args.output.mkdir(parents=True, exist_ok=False)
    started, rows = time.monotonic(), []
    result = {"verdict": "incomplete", "records": rows, "seconds_budget": args.seconds,
              "target": args.target, "commit": os.environ.get("GITHUB_SHA"), "argv": sys.argv,
              "runner_before": runner_context(args.output / "runner-before", Path("/proc/self/cgroup"))}
    report = args.output / "results.json"
    report.write_text(json.dumps(result, indent=2) + "\n")
    # One executable avoids leaving a `go test` child running after a timeout.
    binary = args.output / ("replay.exe" if os.name == "nt" else "replay.test")
    try:
        with (args.output / "build.log").open("w") as log:
            code = subprocess.run(["go", "test", "-c", "-o", str(binary), "./vm"],
                                  cwd=ROOT, stdout=log, stderr=subprocess.STDOUT, check=False,
                                  timeout=BUILD_TIMEOUT_SECONDS).returncode
    except (OSError, subprocess.TimeoutExpired) as error:
        code = -1
        result["build_error"] = str(error)
    result["build_seconds"] = time.monotonic() - started
    started = time.monotonic()
    if code:
        result["error"] = f"replay build exited {code}"
    else:
        corpus = native_corpus(args.cache, "./vm", args.target)
        files = sorted(path for path in corpus.iterdir() if path.is_file()) if corpus.is_dir() else []
        # Rotate through real discoveries rather than checking the same prefix forever.
        if files:
            offset = int(os.environ.get("GITHUB_RUN_NUMBER", "0")) % len(files)
            files = files[offset:] + files[:offset]
        for source in files[:8]:
            remaining = args.seconds - (time.monotonic() - started)
            if remaining < 5:
                break
            digest = hashlib.sha256(source.read_bytes()).hexdigest()
            saved = args.output / digest
            saved.mkdir()
            record = saved / "input"
            record.write_bytes(source.read_bytes())
            attempts = [replay_attempt(binary, record, saved / "first", min(25, remaining))]
            verdict = attempts[0]["verdict"]
            if verdict in ("leak", "heap-candidate"):
                remaining = args.seconds - (time.monotonic() - started)
                if remaining >= 5:
                    attempts.append(replay_attempt(binary, record, saved / "confirm", min(25, remaining)))
                verdict = ("leak" if verdict == "leak" else "retained-growth") if (
                    len(attempts) == 2 and attempts[1]["verdict"] == verdict) else "inconclusive"
            rows.append({"input_path": str(record), "sha256": digest, "attempts": attempts, "verdict": verdict})
            result["elapsed_seconds"] = time.monotonic() - started
            report.write_text(json.dumps(result, indent=2) + "\n")
        verdicts = {row["verdict"] for row in rows} - {"skipped"}
        if verdicts & {"leak", "retained-growth"}:
            result["verdict"] = "finding"
        elif verdicts == {"healthy"}:
            result["verdict"] = "healthy"
        elif not verdicts:
            result["error"] = "no native input completed memory replay within the budget"
    result["elapsed_seconds"] = time.monotonic() - started
    result["runner_after"] = runner_context(args.output / "runner-after", Path("/proc/self/cgroup"))
    report.write_text(json.dumps(result, indent=2) + "\n")
    print(json.dumps(result), flush=True)
    return {"healthy": 0, "finding": 1, "incomplete": 2}[result["verdict"]]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--cache", type=Path)
    parser.add_argument("--target", choices=["FuzzSourceExecution", "FuzzStructuredSourceExecution"])
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--seconds", type=int, default=60)
    parser.add_argument("--observe-runner", action="store_true", help="capture runner resource evidence around a command")
    parser.add_argument("command", nargs=argparse.REMAINDER)
    args = parser.parse_args()
    if args.observe_runner:
        if args.command[:1] != ["--"] or len(args.command) < 2:
            parser.error("--observe-runner requires -- followed by a command")
        return observe_runner_memory(args.command[1:], args.output)
    if args.cache is None or args.target is None or args.command:
        parser.error("replay requires --cache and --target")
    if args.seconds < 5 or args.seconds > 90:
        parser.error("--seconds must be 5..90")
    return replay(args)


if __name__ == "__main__":
    sys.exit(main())
