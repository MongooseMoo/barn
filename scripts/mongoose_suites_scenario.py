"""The world's own test suites, run by its $test_runner in an owned copy.

`--suites` picks what runs: `all`, one share of them such as `2/6` (so several
servers can split the work), or named objects such as `#6038,#2469`. Each suite
has `--deadline-seconds` to finish; one that does not is stopped, and the test
it was in is recorded as `unfinished`.

Every suite adds one JSON line to `suites/suites.jsonl` in the run directory.
A failing test is a result here, not a failure of the scenario:
`compare_suite_results.py` says which outcomes differ between two servers.
"""
from __future__ import annotations

import json
from pathlib import Path
import re

from mongoose_scenario_support import object_ref, require

LISTING = "suite-list.json"
RESULTS = "suites.jsonl"

# Object numbers of every object that declares a test, by the runner's own rule.
LIST_CODE = """
found = {};
for n in [0..toint(max_object())]
  o = toobj(n);
  if (valid(o))
    for v in (verbs(o))
      if (index(v, "test_") && $test_runner:find_tests(o))
        found = {@found, n};
        break;
      endif
    endfor
  endif
  $command_utils:suspend_if_needed(0);
endfor
f = file_open("%s", "w-tn");
try file_writeline(f, generate_json(found)); finally file_close(f); endtry
return length(found);
"""

# run_apart answers after the wait even when the suite is still going; its task
# is then killed, and last_result closes the report at the test it was in. A
# suite the runner refuses to run (it raises) is recorded with that error.
RUN_CODE = """
o = %(suite)s;
row = ["suite" -> tostr(o)];
rows = {};
try
  r = $test_runner:run_apart(o, [], %(wait)d);
  if (going = r:get("running", 0))
    row["unfinished"] = going["id"];
    kill_task(going["task"]);
    r = $test_runner:last_result(o);
  endif
  for t in (r:get("tests", {}))
    e = t["error"];
    rows = {@rows, ["id" -> t["id"], "outcome" -> t["outcome"],
      "error" -> e ? tostr(toliteral(e[1]), ": ", e[2]) | "",
      "at" -> length(e) > 3 ? $list_utils:slice(e[4][1..min(6, $)], {4, 2, 6}) | {},
      "ticks" -> t:get("ticks", -1), "seconds" -> t:get("duration", 0.0)]};
    $command_utils:suspend_if_needed(0);
  endfor
except e (ANY)
  row["raised"] = tostr(toliteral(e[1]), ": ", e[2]);
  row["at"] = $list_utils:slice(e[4][1..min(6, $)], {4, 2, 6});
endtry
row["tests"] = rows;
f = file_open("%(results)s", "a-tn");
try file_writeline(f, generate_json(row)); finally file_close(f); endtry
return length(rows);
"""


def choose(suites, wanted):
    """The object numbers to run, in order, for one `--suites` value."""
    if wanted == "all":
        return suites
    share = re.fullmatch(r"([1-9]\d*)/([1-9]\d*)", wanted)
    if share:
        which, count = map(int, share.groups())
        require(which <= count, f"--suites {wanted}: there are only {count} shares")
        return suites[which - 1::count]
    named = [int(object_ref(name.strip())[1:]) for name in wanted.split(",")]
    missing = sorted(set(named) - set(suites))
    require(not missing, "these objects declare no tests", missing)
    return named


def setup(control, options):
    require(options.iterations == 1, "the suites scenario runs once; use --iterations 1")
    actor, _ = control.eval("return player;")
    files = Path(options.run_dir) / "files"
    if options.suites.startswith("#"):
        suites = [int(name.strip()[1:]) for name in options.suites.split(",")]
    else:
        control.eval(LIST_CODE % LISTING, timeout=600)
        suites = json.loads((files / LISTING).read_text(encoding="utf-8"))
    return {"actor": object_ref(actor), "files": str(files), "declared": len(suites),
            "suites": choose(suites, options.suites)}


def snapshot(control, fixture):
    results = Path(fixture["files"]) / RESULTS
    lines = results.read_text(encoding="utf-8").splitlines() if results.exists() else []
    return {"suites_recorded": len(lines)}


def run(control, fixture, options):
    wait = int(options.deadline_seconds)
    for number in fixture["suites"]:
        control.eval(RUN_CODE % {"suite": f"#{number}", "wait": wait, "results": RESULTS},
                     timeout=wait + 120)
    written = Path(fixture["files"]) / RESULTS
    rows = [json.loads(line) for line in written.read_text(encoding="utf-8").splitlines()]
    require([row["suite"] for row in rows] == [f"#{n}" for n in fixture["suites"]],
            "the results do not hold one line for each suite")
    (Path(options.run_dir) / "suites" / RESULTS).write_text(
        written.read_text(encoding="utf-8"), encoding="utf-8")
    outcomes = {}
    for row in rows:
        for test in row["tests"]:
            outcomes[test["outcome"]] = outcomes.get(test["outcome"], 0) + 1
    return {"completed_iterations": 1, "suites": len(rows), "outcomes": outcomes,
            "raised": sum("raised" in row for row in rows),
            "unfinished": sum("unfinished" in row for row in rows)}


def cleanup(control, fixture):
    """The world is a throwaway copy; its server stops after this."""
    return {"needed": False}
