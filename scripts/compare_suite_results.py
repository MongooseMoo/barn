#!/usr/bin/env python3
"""Compare the world's own test results on Toast and on Barn.

    python scripts/compare_suite_results.py RUN_DIR [RUN_DIR ...]

Each RUN_DIR is the `--out` of a finished `run_mongoose_gameplay.py --scenario
suites`. Runs of one engine are read together, so shares of the suites add up
and repeats show which tests vary by themselves. Barn differs on a test when
none of its outcomes there is one Toast had. Exits 1 when any test differs.
"""
from __future__ import annotations

import argparse
import json
from pathlib import Path
import sys


def placed(error, frames):
    """An error with the innermost place it was raised at."""
    return "{} at {}:{}, line {}".format(error, *frames[0]) if frames else error


def load(directories):
    """{engine: {test: {outcome: error}}}, and each engine's total test seconds."""
    engines, seconds = {"toast": {}, "barn": {}}, {"toast": 0.0, "barn": 0.0}
    for directory in directories:
        engine = json.loads((directory / "manifest-final.json").read_text(encoding="utf-8"))["engine"]
        seen = engines[engine]
        for line in (directory / "suites" / "suites.jsonl").read_text(encoding="utf-8").splitlines():
            row = json.loads(line)
            for test in row["tests"]:
                seen.setdefault(f'{row["suite"]}:{test["id"]}', {})[test["outcome"]] = placed(
                    test["error"], test.get("at"))
                seconds[engine] += test["seconds"]
            if "raised" in row:
                seen.setdefault(row["suite"], {})["raised"] = placed(row["raised"], row.get("at"))
            if "unfinished" in row:
                seen.setdefault(row["suite"], {})["unfinished"] = f'in {row["unfinished"]}'
    return engines, seconds


def compare(toast, barn):
    """Tests whose outcomes differ, that fail with other words, and that vary."""
    differ, reworded, vary = [], [], []
    for test in sorted(toast.keys() | barn.keys()):
        # A suite's own row exists only when it did not finish in the usual way.
        ours, theirs = barn.get(test, {"absent": ""}), toast.get(test, {"absent": ""})
        if not ours.keys() & theirs.keys():
            differ.append(test)
        elif len(ours) > 1 or len(theirs) > 1:
            vary.append(test)
        elif ours != theirs:
            reworded.append(test)
    return differ, reworded, vary


def show(outcomes):
    return "; ".join(f"{outcome} {error}".strip() for outcome, error in sorted(outcomes.items())) or "absent"


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("runs", type=Path, nargs="+", metavar="RUN_DIR")
    options = parser.parse_args(argv)
    engines, seconds = load(options.runs)
    toast, barn = engines["toast"], engines["barn"]
    if not toast or not barn:
        parser.error("needs at least one run of each engine")
    differ, reworded, vary = compare(toast, barn)
    print(f"Tests: {len(toast)} on Toast ({seconds['toast']:.0f} s), {len(barn)} on Barn ({seconds['barn']:.0f} s)")
    for title, tests in (("Barn differs", differ), ("Same failure, other words", reworded),
                         ("Varies from run to run", vary)):
        print(f"\n{title}: {len(tests)}")
        for test in tests:
            print(f"- {test}\n  Toast: {show(toast.get(test, {}))[:400]}\n  Barn: {show(barn.get(test, {}))[:400]}")
    return 1 if differ else 0


if __name__ == "__main__":
    sys.exit(main())
