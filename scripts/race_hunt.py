"""Run the package tests under Go's race detector, over and over, in random
order and on random processor counts, until the time is up. Each data race,
crash or repeated test failure goes to its own log for fuzz_report.py.

CI runs each race test once, in one order, on one processor count. A race shows
only when the schedule brings the two accesses together, so this keeps trying.
"""

import argparse
from concurrent.futures import ThreadPoolExecutor
import json
import os
from pathlib import Path
import random
import re
import shlex
import subprocess
import sys
import threading
import time

# These measure time or allocations, which the race detector changes, and fail
# on most runs. counts_allocations finds the ones that fail now and then.
MEASURING = {
    "vm": "TestSplicedCallsAndOneCodeTryDoNotAllocate",
    "parser": "TestParseMillionDigitIntegerWithoutPathologicalCost",
}
# Some engine tests need two workers, so no run gets a single processor.
PROCESSORS = (2, 3, 4, 6, 8)
RUN_LIMIT = 900
RACE = re.compile(r"^={18}\n(WARNING: DATA RACE\n.*?)^={18}$", re.M | re.S)
CRASH = re.compile(r"^(?:panic:|fatal error:|SIG\w+:|runtime: ).*", re.M | re.S)
FAILED = re.compile(r"^--- FAIL: (\w+)", re.M)


def findings(output):
    """The findings in one failed run's output, as (kind, text)."""
    found = [("data race", text) for text in RACE.findall(output)]
    crash = CRASH.search(output)
    if crash:
        return [*found, ("crash", crash[0])]
    for match in FAILED.finditer(output):
        # The test's own messages are the indented lines under its name.
        body = re.match(r"(?:[ \t].*\n?)*", output[match.end():].partition("\n")[2])[0]
        if "race detected during execution of test" not in body:
            found.append((match[1], match[0] + "\n" + body))
    return found or [("exit", output[-4000:])]


def counts_allocations(directory, test):
    """Whether the body of a package's test counts allocations. The race
    detector adds some, so such a test's failed count says nothing about Barn."""
    for path in directory.glob("*_test.go"):
        body = re.search(rf"^func {test}\(.*?^}}", path.read_text(encoding="utf-8"), re.M | re.S)
        if body:
            return bool(re.search(r"\bAllocsPerRun\(|\.TotalAlloc\b|\.Mallocs\b", body[0]))
    return False


def packages(root):
    listed = subprocess.run(
        ["go", "list", "-f", "{{if or .TestGoFiles .XTestGoFiles}}{{.Dir}}{{end}}", "./..."],
        cwd=root, check=True, capture_output=True, text=True).stdout.split()
    names = [Path(name).relative_to(root).as_posix() for name in listed]
    # The root package holds only a check of the repository's files.
    return [name for name in names if name != "."]


def build(root, package, binaries):
    binary = binaries / (package.replace("/", "_") + ".test")
    subprocess.run(["go", "test", "-race", "-c", "-o", str(binary), f"./{package}"], cwd=root, check=True)
    return binary


class Hunt:
    def __init__(self, root, logs, deadline, version):
        self.root, self.logs, self.deadline, self.version = root, logs, deadline, version
        self.lock = threading.Lock()
        self.runs, self.saved, self.unconfirmed = [], [], []

    def execute(self, binary, package, flags):
        """(exit status, output); a status of None is a run the deadline cut."""
        limit = min(RUN_LIMIT, self.deadline - time.monotonic())
        if limit <= 0:
            return None, ""
        if package in MEASURING:
            flags = [*flags, f"-test.skip=^{MEASURING[package]}$"]
        try:
            done = subprocess.run([str(binary), *flags, f"-test.timeout={RUN_LIMIT - 60}s"], cwd=self.root / package,
                                  stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=limit)
        except subprocess.TimeoutExpired:
            return None, ""
        return done.returncode, done.stdout.decode(errors="replace")

    def run(self, binary, package, processors, seed):
        flags = [f"-test.cpu={processors}", f"-test.shuffle={seed}"]
        started = time.monotonic()
        status, output = self.execute(binary, package, flags)
        if status is None:
            return
        with self.lock:
            self.runs.append({"package": package, "processors": processors, "seed": seed,
                              "seconds": round(time.monotonic() - started, 1), "status": status})
        if status == 0:
            return
        for kind, text in findings(output):
            if kind not in ("data race", "crash", "exit") and (
                    counts_allocations(self.root / package, kind)
                    or not self.repeats(binary, package, processors, kind)):
                with self.lock:
                    self.unconfirmed.append({"package": package, "test": kind, "processors": processors, "seed": seed,
                                             "text": text[-4000:]})
                continue
            self.save(package, processors, seed, text)

    def repeats(self, binary, package, processors, test):
        """Whether a test that failed with no race or crash fails again alone.
        A race build on a busy host can miss a test's own time limit once."""
        return any(self.execute(binary, package, [f"-test.cpu={processors}", f"-test.run=^{test}$"])[0]
                   for _ in range(3))

    def save(self, package, processors, seed, text):
        skip = f" -skip {shlex.quote(f'^{MEASURING[package]}$')}" if package in MEASURING else ""
        with self.lock:
            log = self.logs / f"run-{len(self.saved) + 1:03d}.log"
            self.saved.append({"package": package, "log": log.name})
            log.write_text(f"{self.version}\nreproduce: go test -race ./{package} -count=1 -cpu={processors} "
                           f"-shuffle={seed}{skip}\n{text}\n", encoding="utf-8")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--minutes", type=float, required=True)
    parser.add_argument("--seed", type=int, required=True)
    parser.add_argument("--jobs", type=int, default=2, help="packages tested at once")
    parser.add_argument("--logs", type=Path, required=True, help="one log per finding")
    parser.add_argument("--out", type=Path, required=True, help="results.json and the test binaries")
    parser.add_argument("--package", action="append", help="test only this package, such as engine")
    args = parser.parse_args()
    root = Path.cwd()
    binaries = args.out.resolve() / "bin"
    binaries.mkdir(parents=True, exist_ok=True)
    args.logs.mkdir(parents=True, exist_ok=True)
    version = subprocess.run(["go", "version"], check=True, capture_output=True, text=True).stdout.strip()
    built = {package: build(root, package, binaries) for package in args.package or packages(root)}
    print(f"built {len(built)} race test binaries", flush=True)
    chooser = random.Random(args.seed)
    hunt = Hunt(root, args.logs, time.monotonic() + args.minutes * 60, version)
    with ThreadPoolExecutor(args.jobs) as pool:
        while time.monotonic() < hunt.deadline:
            order = chooser.sample(sorted(built), len(built))
            for future in [pool.submit(hunt.run, built[package], package, chooser.choice(PROCESSORS),
                                       chooser.randrange(1, 1 << 31)) for package in order]:
                future.result()
    finished = {run["package"] for run in hunt.runs}
    outcome = "finding" if hunt.saved else "success" if hunt.runs else "inconclusive"
    result = {"summary": {"outcome": outcome, "runs": len(hunt.runs), "packages": len(built),
                          "not_finished": sorted(set(built) - finished)},
              "seed": args.seed, "findings": hunt.saved, "unconfirmed": hunt.unconfirmed, "runs": hunt.runs}
    (args.out / "results.json").write_text(json.dumps(result, indent=1), encoding="utf-8")
    print(json.dumps(result["summary"]))
    for item in hunt.unconfirmed:
        print(f"failed, not counted: {item['package']} {item['test']}")
    return 0 if outcome == "success" else 1


if __name__ == "__main__":
    sys.exit(main())
