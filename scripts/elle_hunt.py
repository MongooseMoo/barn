"""Check fresh random transaction histories with Elle until the time is up.

elle.yml checks the same three seeds on every change, and new ones once a
night. Here each run of scripts/check_elle.py takes a seed no cycle used
before and a random number of rounds, and half the runs also build Barn with
the race detector. Each finding goes to its own log for fuzz_report.py.
"""

import argparse
from concurrent.futures import ThreadPoolExecutor
import json
import os
from pathlib import Path
import random
import re
import shutil
import subprocess
import sys
import threading
import time

from check_elle import compress_history
from race_hunt import findings

# Measured on a cluster server with other jobs on it: 250 rounds took 49 to
# 62 s, and 160 under the race detector 108 to 111 s. check_elle.py stops a
# workload after five minutes, which a slower host must not reach.
ROUNDS = (40, 80, 160, 250)
RACE_ROUNDS = (20, 40, 80)


CHECK = re.compile(r"^ +\S+_test\.go:\d+: (?!Elle seed=|list-append outcomes=|rw-register outcomes=).*\n(?: {8}.*\n)*", re.M)


def workload_findings(log):
    """(texts, whether the workload stopped early) for a failed go test -v log.

    With -v a test's messages come before its --- FAIL line, not after it."""
    texts, early = [], False
    for kind, text in findings(log):
        if kind not in ("data race", "crash", "exit"):
            checks = "".join(CHECK.findall(log))
            if not checks:
                continue  # only the race detector failed it
            text = f"{text}{checks}"
        early = early or kind != "data race"
        texts.append(text)
    return texts, early


def seed_findings(output, seed):
    """The findings in one failed check_elle.py output directory, as texts."""
    label = f"seed-{seed}"
    results = json.loads((output / "results.json").read_text(encoding="utf-8"))
    texts, early = [], False
    if any(error.startswith(f"{label}: Go workload exited") for error in results["errors"]):
        texts, early = workload_findings(
            (output / f"{label}-go.log").read_text(encoding="utf-8", errors="replace"))
    if early:
        # Its histories are cut short, so Elle's view of them says nothing.
        return texts
    for record in results["results"]:
        verdict, model = record.get("verdict"), record["model"]
        if verdict == "true" and record.get("exit_code") == 0:
            continue
        checker = output / label / f"{model}-elle.log"
        tail = checker.read_text(encoding="utf-8", errors="replace")[-4000:] if checker.is_file() else ""
        if verdict == "false":
            graphs = output / label / f"graphs-{model}"
            witnesses = ", ".join(sorted({path.stem for path in graphs.rglob("*.txt")})) or "no witness"
            texts.append(f"isolation anomaly: {model}: {witnesses}\n{tail}")
        else:
            texts.append(f"error: Elle gave {verdict or 'no verdict'} for {model}\n{tail}")
    texts += [f"error: {error}" for error in results["errors"] if "native goroutine leaks" in error]
    return texts or ["error: " + "\n".join(results["errors"])]


class Hunt:
    def __init__(self, args, version):
        self.args, self.version = args, version
        self.deadline = time.monotonic() + args.minutes * 60
        self.chooser = random.Random(args.seed)
        self.lock = threading.Lock()
        self.runs, self.saved, self.next = [], [], args.seed

    def plan(self):
        """The next (seed, rounds, race), or None when the time is up."""
        with self.lock:
            if time.monotonic() >= self.deadline:
                return None
            self.next += 1
            race = self.next % 2 == 0
            return self.next, self.chooser.choice(RACE_ROUNDS if race else ROUNDS), race

    def command(self, seed, rounds, jar, java, output):
        return ["python3", "scripts/check_elle.py", "--jar", jar, "--java", java, "--output", output,
                "--cases", "seeds", "--seeds", str(seed), "--rounds", str(rounds)]

    def check(self, seed, rounds, race, output):
        flags = f"{os.environ.get('GOFLAGS', '')} -race".strip() if race else os.environ.get("GOFLAGS", "")
        command = self.command(seed, rounds, str(self.args.jar), self.args.java, str(output))
        return subprocess.run([sys.executable, *command[1:]], env={**os.environ, "GOFLAGS": flags},
                              stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, errors="replace")

    def work(self):
        while (plan := self.plan()) is not None:
            seed, rounds, race = plan
            output = self.args.out / f"seed-{seed}"
            started = time.monotonic()
            done = self.check(seed, rounds, race, output)
            if done.returncode and not (output / "results.json").is_file():
                raise RuntimeError(f"check_elle.py stopped without results for seed {seed}:\n{done.stdout[-4000:]}")
            with self.lock:
                self.runs.append({"seed": seed, "rounds": rounds, "race": race, "status": done.returncode,
                                  "seconds": round(time.monotonic() - started, 1)})
            if done.returncode == 0:
                shutil.rmtree(output)
                continue
            for text in seed_findings(output, seed):
                self.save(seed, rounds, race, text)
            for history in list(output.rglob("*.edn")):
                compress_history(history)

    def save(self, seed, rounds, race, text):
        command = " ".join(self.command(seed, rounds, "$ELLE_JAR", "java", "elle-replay"))
        with self.lock:
            log = self.args.logs / f"run-{len(self.saved) + 1:03d}.log"
            self.saved.append({"seed": seed, "log": log.name})
            log.write_text(f"{self.version}\nreproduce: {'GOFLAGS=-race ' if race else ''}{command}\n{text}\n",
                           encoding="utf-8")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--jar", type=Path, required=True)
    parser.add_argument("--java", default="java")
    parser.add_argument("--minutes", type=float, required=True)
    parser.add_argument("--seed", type=int, required=True, help="the first seed is the one after this")
    parser.add_argument("--jobs", type=int, default=1, help="seeds checked at once; each uses four processors")
    parser.add_argument("--logs", type=Path, required=True, help="one log per finding")
    parser.add_argument("--out", type=Path, required=True, help="results.json and each rejected seed's evidence")
    args = parser.parse_args()
    args.jar, args.out = args.jar.resolve(), args.out.resolve()
    args.out.mkdir(parents=True, exist_ok=True)
    args.logs.mkdir(parents=True, exist_ok=True)
    version = subprocess.run(["go", "version"], check=True, capture_output=True, text=True).stdout.strip()
    hunt = Hunt(args, version)
    with ThreadPoolExecutor(args.jobs) as pool:
        for worker in [pool.submit(hunt.work) for _ in range(args.jobs)]:
            worker.result()
    outcome = "finding" if hunt.saved else "success" if hunt.runs else "inconclusive"
    summary = {"outcome": outcome, "seeds": len(hunt.runs), "race_seeds": sum(run["race"] for run in hunt.runs),
               "rounds": sum(run["rounds"] for run in hunt.runs)}
    (args.out / "results.json").write_text(
        json.dumps({"summary": summary, "findings": hunt.saved, "runs": hunt.runs}, indent=1), encoding="utf-8")
    print(json.dumps(summary))
    return 0 if outcome == "success" else 1


if __name__ == "__main__":
    sys.exit(main())
