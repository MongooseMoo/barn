#!/usr/bin/env python3
"""Barn writes a database, Toast loads that file, and both must see the same world.

Each case is one input database that Barn's production checkpoint writer
writes (``barn offline-checkpoint``: Runtime.TaskSnapshots, then
dbformat.WriteCheckpoint, as the running server does). Barn and Toast then
each load an identical copy of the written file, with no server: Barn through
``barn eval --file``, Toast in emergency mode (scripts/bench_differ.py
lane_scripts). Both walk every object header number in the file (#0 to the last,
anonymous objects' numbers included, which read as invalid) and print, per object:

- O: name, owner, player/programmer/wizard/r/w/f flags, parents, location,
  contents;
- P: every property it has, defined or inherited: definer, name,
  property_info, is_clear_property, and the value unless clear;
- V: every verb defined on it: verb_info, verb_args, verb_code.

The printed results must be identical, except the order of a map's WAIF and
anonymous-object keys inside a property value, which Toast orders by memory
address (same_record). Barn also reads the written file back
(``barn offline-checkpoint`` on a copy), and the counts of queued and
suspended (with interrupted) tasks that Barn wrote, Barn read back, and Toast
wrote when it saved its copy at ``quit`` must agree. A case fails when Toast
refuses the file, when anything printed or counted differs, or when Barn kept
a task in its own frame form (engine/task_factory.go TaskSnapshots logs each
with its reason), because Toast cannot load that task.

Subcommands:

``worlds [CORPUS_DIR...]``: generated worlds. Each choice record (Go fuzz
corpus file, e.g. FuzzWorldCheckpointEffects inputs) and each built-in seed is
rendered by ``moo-fuzz-source --generator toast-world`` (fuzzseed.ToastWorld),
run on a copy of ``--db`` by ``offline-checkpoint --run``, and compared. The
report (``<out>/report.md``) names each failing world with its choices and
source, in the form scripts/fuzz_report.py reads. The built-in seeds run
first; the corpus worlds follow in the order sha256(--seed + origin) gives,
and with --minutes no world starts after that time, so a cycle covers part of
a large corpus and the next cycle's seed starts elsewhere
(scripts/fuzz_cross_engine.py does the same).

``database PATH``: one existing database (the Mongoose dump), checkpointed
without running anything. It holds real players' data, so everything printed,
and report.md and results.json, hold only counts and fixed text; the raw
transcripts stay under ``--out``, which the caller keeps private.

With ``--exporter DB`` the game's own export is compared as well. DB is a
Mongoose save whose $porting_utils:export() writes a whole world to a file
(scripts/compare_world_exports.py). After the walk both engines export the
file Barn wrote, and the exports must match up to the waiting tasks, which
``barn eval`` does not load. ``database`` also has Toast export the input
itself: that export and Toast's export of the file Barn wrote must match
whole, tasks with their stacks and variables included. A generated world has
no exporter, so it is read out of DB and installed in each engine after the
walk; its source and the exports, which hold it, are never written under
``--out``, which the fuzz job uploads.

Exit status: 0 every case compared and agreed, 1 a case failed, 2 a harness
failure or nothing compared.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time
from collections import deque
from concurrent.futures import ThreadPoolExecutor
from itertools import zip_longest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
from bench_differ import (REPO, TOAST, build_barn_linux, lane_scripts, run_wsl, sha256,  # noqa: E402
                          to_wsl, write_inputs)
from compare_world_exports import compare as compare_exports  # noqa: E402
from fuzz_differential import MAX_LINE, iter_results, preamble, render_choices  # noqa: E402
from moo_literal import LiteralError, parse_literal  # noqa: E402

# The walk reads every property and verb of every object in one input each,
# so it gets the largest budget both engines accept. One object's property
# record can outgrow the world's own size limits (Mongoose #42804's is 82 MB),
# and both engines abort a task whose concatenation passes them (Toast
# execute.cc PUSH_ERROR_UNLESS_QUOTA), so the walk sets them to 0, which both
# read as no limit (Toast options.h; Barn builtins/limits.go canonicalizeLimit).
# After an input that lasts task_lag_threshold seconds or more, both engines
# call #0:handle_lagging_task (Toast execute.cc run_interpreter; Barn
# engine/lag_callback.go). Mongoose's announces a run of 5 seconds to its
# wizards, which changes the world in whichever engine was slow. Below 0.1
# neither engine calls it.
WALK_TICKS = 2147483647
WALK_SECONDS = 36000
WALK_OPTIONS = {"max_string_concat": 0, "max_list_value_bytes": 0, "max_map_value_bytes": 0,
                "task_lag_threshold": 0.0}
TIMEOUT = 7200

BARN_FORM = "Toast could not load this checkpoint: task kept in Barn's frame form"
WROTE_RE = re.compile(r"^wrote .*: (\d+) queued, (\d+) suspended or interrupted tasks", re.M)
OMITTED_RE = re.compile(r"^omitted task (\d+): ", re.M)
READ_RE = re.compile(r"^read: (\d+) queued, (\d+) suspended or interrupted tasks", re.M)
TOAST_TASKS_RE = re.compile(r"^TOAST TASKS (\d+) (queued|suspended|interrupted) tasks$", re.M)
REPAIR_RE = re.compile(r"VALIDATE: (?!Phase \d|Check for |Done through #)")
RECORD_RE = re.compile(r'=> \{"([OPV])(\d+)", (.*)\}', re.DOTALL)

# Choice records that always run, so a cycle with no retained corpus still
# compares worlds: one per action of fuzzseed.ToastWorld, the text action with
# characters of one to four UTF-8 bytes, and a mixed history.
SEEDS = REPO / "scripts" / "testdata" / "toast-world-seeds"


# The exporter: $porting_utils:export and what it calls. Of its properties
# only these three, which say how to export, are read from the save.
EXPORT_FILE = "world.jsonl"
EXPORTER_VALUES = ("builtin_props", "schema_version", "special_match")
# One task cannot export the Mongoose world: Toast allows a task 2147483647
# ticks at most, and $porting_utils:export suspends when they run out, which an
# emergency-mode input does not survive. So each input exports one range of
# object numbers, and the last one the waiting tasks too. An exporter that takes
# no range does everything in the first input.
EXPORT_PARTS = 16
EXPORT_INPUTS = [f'p = $porting_utils; ranged = index(tostr(@verb_code(p, "export")), "?first"); m = toint(max_object()); '
                 f'r = ranged ? p:export("{EXPORT_FILE}", {f"m * {part} / {EXPORT_PARTS} + 1" if part else 0}, '
                 f'm * {part + 1} / {EXPORT_PARTS}) | {f"""["objects" -> 0]""" if part else f"""p:export("{EXPORT_FILE}")"""}; '
                 'return r["objects"];' for part in range(EXPORT_PARTS)]
EXPORTER_INPUT = ('p = $porting_utils; r = {}; for v, i in (verbs(p)) r = {@r, {v, verb_args(p, i), verb_code(p, i)}}; '
                  'endfor return generate_json({r, {'
                  + ", ".join(f'{{"{name}", toliteral(p.{name})}}' for name in EXPORTER_VALUES) + '}});')
# Barn reads a save within this much memory; the CI machines have 11 GB.
BARN_MEMORY = "GOMEMLIMIT=6GiB"


def moo_string(text: str) -> str:
    return '"' + text.replace("\\", "\\\\").replace('"', '\\"') + '"'


def exporter_inputs(verbs: list, values: list) -> list[str]:
    """The inputs that install the exporter as a new object, $porting_utils,
    and nothing it does not reach: :export, the verbs of its own that those
    call, and the properties they name, empty but for EXPORTER_VALUES."""
    code = {name: (args, lines) for name, args, lines in verbs}
    wanted, queue = [], ["export"]
    while queue:
        name = queue.pop()
        if name in wanted:
            continue
        wanted.append(name)
        queue += [called for called in re.findall(r"\bthis:(\w+)", "\n".join(code[name][1])) if called in code]
    literals = dict(values)
    names = sorted({name for verb in wanted for name in re.findall(r"\bthis\.(\w+)", "\n".join(code[verb][1]))})
    p = "$porting_utils"
    inputs = ['for n in ({"nothing", "porting_utils"}) if (!(n in properties(#0))) '
              'add_property(#0, n, #-1, {#0.owner, "r"}); endif endfor '
              "#0.porting_utils = create(#-1); return 0;",
              f'add_property({p}, "lines", {{}}, {{{p}.owner, ""}}); return 0;']
    present = {"lines", *re.findall(r"\w+", literals["builtin_props"])}
    for name in names:
        if name not in present:
            inputs.append(f'add_property({p}, "{name}", {literals.get(name, "{}")}, {{{p}.owner, ""}}); return 0;')
    for name in wanted:
        args, lines = code[name]
        inputs.append(f'add_verb({p}, {{{p}.owner, "rxd", "{name}"}}, {{{", ".join(map(moo_string, args))}}}); return 0;')
        inputs += [f"{p}.lines = {{@{p}.lines, {moo_string(line)}}}; return 0;" for line in lines]
        inputs.append(f'e = set_verb_code({p}, "{name}", {p}.lines); e && raise(E_INVARG, "{name}", e); '
                      f"{p}.lines = {{}}; return 0;")
    assert all(len(";;" + line) <= MAX_LINE for line in inputs)
    return inputs


def read_exporter(db: Path, barn_bin: Path) -> list[str]:
    """The inputs that install db's exporter in another world."""
    proc = run_wsl(f"set -euo pipefail; d=$(mktemp -d); trap 'rm -rf \"$d\"' EXIT; cp {to_wsl(db)} \"$d/in.db\"; "
                   f"cat > \"$d/in.txt\" <<'EOF'\n{EXPORTER_INPUT}\nEOF\n"
                   f"cp {to_wsl(barn_bin)} \"$d/barn\"; chmod +x \"$d/barn\"; cd \"$d\"; "
                   f"GOMEMLIMIT=2GiB ./barn eval --db in.db --log-dir= --file in.txt 2>/dev/null", TIMEOUT)
    results = list(iter_results(proc.stdout.splitlines(keepends=True)))
    if proc.returncode != 0 or len(results) != 1 or not results[0].startswith('=> "'):
        raise RuntimeError(f"no exporter was read from {db.name}: barn eval exited {proc.returncode}")
    return exporter_inputs(*json.loads(unescape(results[0][3:])))


def compare_export(case: dict, name: str, first: Path, second: Path, *, world_only: bool, keep_details: bool) -> None:
    """Compare two exports; a difference is a finding of this name."""
    result = compare_exports(first, second, world_only=world_only)
    case.setdefault("exports", {})[name] = {"records": result["records"], "renumbered": result["renumbered"]}
    if result["different"]:
        finding = {"kind": f"export: {name}", "counts": dict(result["different"])}
        if keep_details:
            finding["records"] = [list(detail) for detail in result["details"][:50]]
        case["findings"].append(finding)


def walk_inputs(max_object: int) -> list[str]:
    """The preamble, then max_object(), then the O, P and V inputs of each
    object. Each fits one emergency-mode line."""
    def guarded(key: str, body: str) -> str:
        return (f'try o = #{key[1:]}; if (!valid(o)) return {{"{key}", "invalid"}}; endif {body} '
                f'except e (ANY) return {{"{key}", "raised", e[1], e[2]}}; endtry')
    # The walk reads the world; it must not run the world's code. Both engines
    # load $server_options' protect_ flags at startup and redirect a protected
    # builtin to #0:bf_<name> (Toast functions.cc call_bi_func), and Mongoose
    # protects add_property with a wrapper that announces an event, which
    # queues a delivery under task ids into a property the walk then reads
    # (Toast's ids are random, Barn's are not). So the first input clears
    # every protect_ flag and reloads before the preamble's add_property; the
    # walk then calls only the real builtins, as the wizard it runs as.
    lines = ['for a in ({$server_options, @ancestors($server_options)}) for p in (properties(a)) '
             'if (index(p, "protect_") == 1 && $server_options.(p)) $server_options.(p) = 0; endif '
             'endfor endfor load_server_options(); '
             + preamble(WALK_TICKS, WALK_SECONDS, WALK_OPTIONS), 'return {"M0", max_object()};']
    for n in range(max_object + 1):
        lines.append(guarded(f"O{n}", f'return {{"O{n}", o.name, o.owner, {{is_player(o), o.programmer, '
                                       'o.wizard, o.r, o.w, o.f}, parents(o), o.location, o.contents};'))
        # Definers are sorted: Barn's ancestors() order is not Toast's for
        # an object with several parents (a builtin difference, not the
        # file's). Not with sort(): Toast runs it in a thread, so in
        # emergency mode the input suspends. Values go through toliteral():
        # barn eval prints a WAIF as <waif #N> where Toast prints its literal.
        lines.append(guarded(f"P{n}", 'd = {}; for a in ({o, @ancestors(o)}) i = 1; '
                                       'while (i <= length(d) && d[i] < a) i = i + 1; endwhile '
                                       'd = listinsert(d, a, i); endfor '
                                       'r = {}; for a in (d) for p in (properties(a)) '
                                       'c = is_clear_property(o, p); '
                                       'r = {@r, {a, p, property_info(o, p), c, c ? 0 | toliteral(o.(p))}}; '
                                       'endfor endfor '
                                       f'return {{"P{n}", r}};'))
        lines.append(guarded(f"V{n}", 'r = {}; for i in [1..length(verbs(o))] '
                                       'r = {@r, {verb_info(o, i), verb_args(o, i), verb_code(o, i)}}; endfor '
                                       f'return {{"V{n}", r}};'))
    assert all(len(";;" + line) <= MAX_LINE for line in lines)
    return lines


def object_count(path: Path) -> int:
    """The highest object header number in a database file: the run of object
    headers "#0", "#1", ... ("# N recycled" for a recycled slot) in order.
    Anonymous objects are written after the permanent ones as further
    batches numbered on from them (Toast db_file.cc write_db_file), so this
    can exceed max_object(); the walk then reads those numbers as invalid
    on both engines."""
    expect = 0
    with path.open("rb") as f:
        for line in f:
            line = line.rstrip(b"\r\n")
            if line in (b"#%d" % expect, b"# %d recycled" % expect):
                expect += 1
    return expect - 1


def barn_form_tasks(log_dir: Path) -> list[dict]:
    """Each task the writer kept in Barn's frame form, from its WARN records."""
    found = []
    for log in sorted(log_dir.glob("*.jsonl")):
        for line in log.read_text(encoding="utf-8", errors="replace").splitlines():
            try:
                record = json.loads(line)
            except json.JSONDecodeError:
                continue
            if record.get("msg") == BARN_FORM:
                found.append({"task_id": record.get("task_id"), "reason": record.get("reason", "")})
    return found


def go_formats() -> list[tuple[str, re.Pattern]]:
    """Every Errorf/errors.New/mismatch literal in Barn's non-test Go source,
    longest first, with a pattern matching what it formats to."""
    literal = re.compile(r'(?:Errorf|errors\.New|mismatch)\("((?:[^"\\\n]|\\.)*)"')
    formats = set()
    for path in REPO.rglob("*.go"):
        if path.name.endswith("_test.go") or ".tmp" in path.parts or ".fuzz" in path.parts:
            continue
        formats.update(literal.findall(path.read_text(encoding="utf-8", errors="replace")))
    compiled = []
    for text in sorted(formats, key=len, reverse=True):
        text = text.replace('\\"', '"').replace("\\n", "\n").replace("\\t", "\t").replace("\\\\", "\\")
        pieces = [piece for piece in re.split(r"(%%|%[-+# 0-9.]*[a-zA-Z])", text) if piece]
        # A format that is mostly verbs ("%s: %w") would say nothing.
        if sum(c.isalpha() for piece in pieces if not piece.startswith("%") for c in piece) < 5:
            continue
        # Only a format with one wrapped error is followed into it.
        wrapped = pieces.count("%w") == 1
        verbs = {"%%": "%", "%d": r"-?\d+", "%w": "(?P<w>.*)" if wrapped else ".*?"}
        pattern = "".join(re.escape(piece) if not piece.startswith("%") else verbs.get(piece, ".*?")
                          for piece in pieces)
        compiled.append((text, re.compile(pattern, re.S)))
    return compiled


def public_reason(reason: str, formats: list[tuple[str, re.Pattern]]) -> str:
    """reason spelled only with Barn's own format strings, which are public:
    what they formatted in (object numbers, verb names) is left out."""
    for text, pattern in formats:
        m = pattern.fullmatch(reason)
        if not m:
            continue
        if "w" not in pattern.groupindex:
            return text
        inner = public_reason(m["w"], formats)
        if inner != NOT_SHOWN:
            return text.replace("%w", inner)
    return NOT_SHOWN


NOT_SHOWN = "(not a fixed string in the Go source; not shown)"


def _unordered_key(key) -> bool:
    return key[0] == "waif" or key == ("atom", "*anonymous*")


def canonical(v):
    """v with each map's run of WAIF or anonymous-object keys sorted. Toast
    orders those keys by memory address (src/utils.cc compare(), TYPE_WAIF and
    TYPE_ANON), so their order is not part of the database."""
    if v[0] == "list":
        return ("list", tuple(canonical(x) for x in v[1]))
    if v[0] == "map":
        entries = [(canonical(k), canonical(x)) for k, x in v[1]]
        out, run = [], []
        for entry in entries + [None]:
            if entry is not None and _unordered_key(entry[0]):
                run.append(entry)
                continue
            out += sorted(run, key=repr)
            run = []
            if entry is not None:
                out.append(entry)
        return ("map", tuple(out))
    return v


def unescape(spelling: str) -> str:
    """The text of a MOO string literal."""
    return re.sub(r"\\(.)", r"\1", spelling[1:-1], flags=re.S)


def same_record(toast: str, barn: str) -> bool:
    """Whether two walk records agree once the order of WAIF and anonymous
    keys inside each P value's literal is set aside. Anything that does not
    parse stays a difference."""
    if toast == barn:
        return True
    try:
        records = []
        for text in (toast, barn):
            if not text.startswith("=> "):
                return False
            record = parse_literal(text[3:])
            if record[0] != "list" or len(record[1]) != 2 or record[1][0][1][:2] != '"P':
                return False
            entries = []
            for entry in record[1][1][1]:
                fields = list(entry[1])
                if len(fields) == 5 and fields[3] == ("atom", "0") and fields[4][0] == "atom" \
                        and fields[4][1].startswith('"'):
                    fields[4] = canonical(parse_literal(unescape(fields[4][1])))
                entries.append(tuple(fields))
            records.append((record[1][0], tuple(entries)))
        return records[0] == records[1]
    except (LiteralError, IndexError, TypeError):
        return False


def first_difference(toast: str, barn: str, width: int = 300) -> tuple[str, str]:
    """Both records from just before their first differing character."""
    i = next((i for i, (a, b) in enumerate(zip(toast, barn)) if a != b), min(len(toast), len(barn)))
    start = max(0, i - 40)
    cut = lambda s: ("..." if start else "") + s[start:start + width] + ("..." if len(s) > start + width else "")
    return cut(toast), cut(barn)


def compare_walk(case: dict, work: Path, inputs: int, max_object: int, *, keep_details: bool) -> None:
    toast_count = barn_count = 0
    m0 = None
    counts: dict[str, int] = {}
    differing = []
    with ((work / "toast_stdout.txt").open(encoding="utf-8", errors="replace") as toast,
          (work / "barn_stdout.txt").open(encoding="utf-8", errors="replace") as barn):
        for index, (t, b) in enumerate(zip_longest(iter_results(toast), iter_results(barn))):
            toast_count += t is not None
            barn_count += b is not None
            if index == 1 and b is not None:
                m0 = re.fullmatch(r'=> \{"M0", #(-?\d+)\}', b)
            if index == 0 or t is None or b is None or same_record(t, b):
                continue
            m = RECORD_RE.fullmatch(b) or RECORD_RE.fullmatch(t)
            kind = m[1] if m else "?"
            counts[kind] = counts.get(kind, 0) + 1
            if keep_details:
                differing.append({"input": index, "key": m[1] + m[2] if m else "?", "kind": kind,
                                  "toast": t, "barn": b})
    if toast_count != inputs or barn_count != inputs:
        case["error"] = f"result records: toast {toast_count}, barn {barn_count}, inputs {inputs}"
        return
    if not m0 or int(m0[1]) > max_object:
        case["error"] = f"barn's max_object() is past #{max_object}, the file's last object header"
        return
    case["objects"] = int(m0[1]) + 1
    case["records"] = inputs - 1
    if counts:
        finding = {"kind": "walk", "counts": counts}
        if keep_details:
            finding["records"] = differing
        case["findings"].append(finding)


def build_world_checker(out: Path) -> Path:
    checker = out.resolve() / ("moo-fuzz-source.exe" if os.name == "nt" else "moo-fuzz-source")
    subprocess.run(["go", "build", "-o", checker, "./cmd/moo-fuzz-source"], cwd=REPO, check=True)
    return checker


def check_setup(case: dict, writer, log_dir: Path, checkpoint: Path, checker: Path) -> None:
    read, wrote = READ_RE.search(writer.stdout), WROTE_RE.search(writer.stdout)
    setup = case["setup"] = {
        "writer_exit": writer.returncode, "status": "incomplete",
        "input_counts": list(map(int, read.groups())) if read else None,
        "written_counts": list(map(int, wrote.groups())) if wrote else None,
    }
    error = ""
    for log in sorted(log_dir.glob("*.jsonl")):
        for line in log.read_text(encoding="utf-8", errors="replace").splitlines():
            try:
                record = json.loads(line)
            except json.JSONDecodeError:
                continue
            if record.get("level") == "ERROR":
                error = record.get("error") or record.get("msg") or line
                break
        if error:
            break
    if writer.returncode or not wrote:
        reason = writer.stderr.strip() or "writer failed or omitted the write summary"
    else:
        check = subprocess.run([checker, "--check-world", checkpoint], capture_output=True,
                               text=True, timeout=TIMEOUT)
        if check.returncode == 0:
            setup["status"] = "complete"
            return
        reason = check.stderr.strip() or "checkpoint setup check failed"
    setup["first_error"] = error or reason
    case["error"] = f"incomplete setup: {error + ': ' if error else ''}{reason}"


def run_case(name: str, source_db: Path, work: Path, barn_bin: Path, toast: str, program: str | None,
             checker: Path | None = None, *, toast_loadable: bool = False,
             exporter: list[str] | None = None, promote_numbers: bool = False, private: Path | None = None) -> dict:
    """Compare the Barn-written file in both engines. For a Toast-loadable
    conversion, compare the input world in Barn with the converted world in
    Toast, and compare task counts after conversion. exporter is the inputs
    that install the exporter, none when the world has its own; without it
    (None) no export is compared. promote_numbers says the Toast build
    promotes numbers, so Barn must too: equal(0, 0.0) is true then. private is
    where the engines' inputs and exports go: work, or a temporary directory
    when an exporter is installed, because its source is private."""
    if exporter and private is None:
        with tempfile.TemporaryDirectory() as directory:
            return run_case(name, source_db, work, barn_bin, toast, program, checker, toast_loadable=toast_loadable,
                            exporter=exporter, promote_numbers=promote_numbers, private=Path(directory))
    private = private or work
    work.mkdir(parents=True, exist_ok=True)
    case: dict = {"name": name, "findings": []}
    written = work / "barn.db"
    shutil.copyfile(source_db, written)
    run = ""
    if program is not None:
        (work / "world.moo").write_text(program, encoding="utf-8", newline="\n")
        run = f" --run {to_wsl(work / 'world.moo')}"
    log_dir = work / "writer-log"
    conversion = " --toast-loadable" if toast_loadable else ""
    writer = run_wsl(f"set -euo pipefail; {to_wsl(barn_bin)} offline-checkpoint --db {to_wsl(written)}{run}{conversion} "
                     f"--log-dir={to_wsl(log_dir)} --log-level=warn", TIMEOUT)
    (work / "writer.txt").write_text(f"exit {writer.returncode}\n{writer.stdout}\n--- STDERR ---\n{writer.stderr}",
                                     encoding="utf-8")
    wrote = WROTE_RE.search(writer.stdout)
    if program is not None:
        if checker is None:
            raise ValueError("generated world requires a checkpoint checker")
        check_setup(case, writer, log_dir, work / "barn.db.new", checker)
        if case.get("error"):
            return case
    if writer.returncode != 0 or not wrote:
        case["error"] = f"barn offline-checkpoint exited {writer.returncode}"
        return case
    checkpoint = work / "barn.db.new"
    case["file"] = {"size": checkpoint.stat().st_size, "sha256": sha256(checkpoint)}
    case["tasks"] = {"barn wrote": [int(wrote[1]), int(wrote[2])]}
    reasons = barn_form_tasks(log_dir)
    if toast_loadable:
        omitted = sorted(int(task_id) for task_id in OMITTED_RE.findall(writer.stdout))
        case["omitted"] = len(omitted)
        if omitted != sorted({task["task_id"] for task in reasons}):
            case["findings"].append({"kind": "omission report differs from Barn-frame tasks"})
        reasons = []
    if reasons:
        case["findings"].append({"kind": "barn-form task", "tasks": reasons})

    # Every reader loads its own copy. Only Barn's world walk uses the source
    # database when comparing across a conversion.
    copies = {}
    checkpoint_digest = (case["file"]["size"], case["file"]["sha256"])
    input_digest = (source_db.stat().st_size, sha256(source_db)) if toast_loadable else checkpoint_digest
    for reader in ("barn", "toast", "readback"):
        copy = work / f"{reader}-in.db"
        original = toast_loadable and reader == "barn"
        shutil.copyfile(source_db if original else checkpoint, copy)
        copies[reader] = {"size": copy.stat().st_size, "sha256": sha256(copy)}
        if (copies[reader]["size"], copies[reader]["sha256"]) != (input_digest if original else checkpoint_digest):
            case["error"] = f"{reader}'s database copy differs from its source"
            return case
    case["copies"] = copies

    readback = run_wsl(f"set -euo pipefail; d=$(mktemp -d); trap 'rm -rf \"$d\"' EXIT; "
                       f"cp {to_wsl(work / 'readback-in.db')} \"$d/in.db\"; "
                       f"{to_wsl(barn_bin)} offline-checkpoint --db \"$d/in.db\" --log-dir=", TIMEOUT)
    (work / "readback.txt").write_text(f"exit {readback.returncode}\n{readback.stdout}\n--- STDERR ---\n"
                                       f"{readback.stderr}", encoding="utf-8")
    read = READ_RE.search(readback.stdout)
    if readback.returncode != 0 or not read:
        case["findings"].append({"kind": "barn cannot read its file",
                                 "detail": f"offline-checkpoint exited {readback.returncode}"})
    else:
        case["tasks"]["barn read"] = [int(read[1]), int(read[2])]

    max_object = max(object_count(checkpoint), object_count(source_db)) if toast_loadable else object_count(checkpoint)
    lines = walk_inputs(max_object)
    case["object headers"] = max_object + 1
    write_inputs(work / "barn_in.txt", lines, "barn")
    write_inputs(work / "toast_in.txt", [";;" + line for line in lines], "toast")
    lines += [] if exporter is None else [*exporter, *EXPORT_INPUTS]
    keep_file = None if exporter is None else (EXPORT_FILE, private)
    write_inputs(private / "barn_in.txt", lines, "barn")
    write_inputs(private / "toast_in.txt", [";;" + line for line in lines], "toast")
    scripts = {lane: lane_scripts(work / f"{lane}-in.db", barn_bin, toast, private / "barn_in.txt",
                                  private / "toast_in.txt", barn_promote_numbers=promote_numbers,
                                  keep_file=keep_file)[lane] for lane in ("barn", "toast")}
    scripts["barn"] = f"export {BARN_MEMORY}; {scripts['barn']}"
    if exporter is not None and program is None:
        write_inputs(private / "original_in.txt", [";;" + line for line in (lines[0], *exporter, *EXPORT_INPUTS)], "toast")
        (private / "original").mkdir(exist_ok=True)
        scripts["original"] = lane_scripts(source_db, barn_bin, toast, private / "original_in.txt",
                                           private / "original_in.txt", keep_file=(EXPORT_FILE, private / "original"))["toast"]
    # Toast saves its copy at quit. Its task counts are what it loaded only
    # when it ran nothing: in the Mongoose world the walk's own inputs fork
    # tasks on Toast (each add_property of a new $server_options limit forks
    # two, and an uncaught error runs #0:handle_uncaught_error), so a
    # separate load that quits at once is counted.
    write_inputs(work / "toast_count_in.txt", [], "toast")
    scripts["toast_count"] = (lane_scripts(work / "toast-in.db", barn_bin, toast, work / "toast_count_in.txt",
                                           work / "toast_count_in.txt")["toast"]
                              + " && { grep -E '^[0-9]+ (queued|suspended|interrupted) tasks$' \"$d/out.db\""
                              " || true; } | sed 's/^/TOAST TASKS /'")

    def run_lane(lane: str) -> subprocess.CompletedProcess:
        with ((work / f"{lane}_stdout.txt").open("wb") as stdout,
              (work / f"{lane}_stderr.txt").open("wb") as stderr):
            return run_wsl(scripts[lane], TIMEOUT, stdout=stdout, stderr=stderr)

    # Barn runs beside the Toast lanes, which run one after another: at most
    # two engines hold the world at once.
    with ThreadPoolExecutor(1) as executor:
        barn_lane = executor.submit(run_lane, "barn")
        procs = {lane: run_lane(lane) for lane in scripts if lane != "barn"}
        procs["barn"] = barn_lane.result()
    for lane in scripts:
        proc = procs[lane]
        stdout_path = work / f"{lane}_stdout.txt"
        stderr_path = work / f"{lane}_stderr.txt"
        if proc.returncode != 0:
            if lane == "original":
                case["error"] = f"toast exited {proc.returncode} exporting the input database"
            elif lane != "barn":
                # Toast's errlog lines begin "*** ".
                with stderr_path.open(encoding="utf-8", errors="replace") as stderr:
                    log = deque((line.rstrip("\n") for line in stderr if "*** " in line), maxlen=5)
                case["findings"].append({"kind": "toast refused the file", "exit": proc.returncode, "log": list(log)})
            else:
                case["error"] = f"barn eval exited {proc.returncode}"
            return case
        if lane == "toast_count":
            counts = {}
            with stdout_path.open(encoding="utf-8", errors="replace") as stdout:
                for line in stdout:
                    match = TOAST_TASKS_RE.match(line)
                    if match:
                        counts.setdefault(match[2], int(match[1]))
            case["tasks"]["toast read"] = [counts.get("queued"), (counts.get("suspended") or 0)
                                           + (counts.get("interrupted") or 0)]
            continue
        if lane == "toast":
            # Toast's load prints VALIDATE phase banners and "Done through #N"
            # progress every time; any other VALIDATE line is a repair of
            # what Barn wrote (db_file.cc).
            repair_count = 0
            repairs = []
            with stderr_path.open(encoding="utf-8", errors="replace") as stderr:
                for line in stderr:
                    if REPAIR_RE.search(line):
                        repair_count += 1
                        if len(repairs) < 5:
                            repairs.append(line.rstrip("\n"))
            case["toast_repairs"] = repair_count
            if repair_count:
                case["findings"].append({"kind": "toast repaired the file", "log": repairs})

    if len({tuple(v) for v in case["tasks"].values()}) != 1:
        case["findings"].append({"kind": "task counts", "counts": case["tasks"]})
    compare_walk(case, work, len(lines), max_object, keep_details=program is not None)
    if exporter is None or case.get("error"):
        return case
    kept = [private / f"{lane}_{EXPORT_FILE}" for lane in ("toast", "barn")]
    compare_export(case, "Barn and Toast on Barn's file", *kept, world_only=True, keep_details=program is not None)
    if "original" in scripts:
        original = private / "original" / f"toast_{EXPORT_FILE}"
        compare_export(case, "Toast on the input and on Barn's file", original, kept[0], world_only=False,
                       keep_details=False)
        kept.append(original)
    if not case["findings"]:
        for path in kept:
            path.unlink()
    return case


def finding_lines(case: dict) -> tuple[str, str, str]:
    """(summary, toast line, barn line) of a case's first finding."""
    finding = case["findings"][0]
    kind = finding["kind"]
    if kind == "walk":
        first = finding["records"][0]
        toast, barn = first_difference(first["toast"], first["barn"])
        return (f"{len(finding['records'])} walk records differ; first {first['key']}",
                json.dumps(toast, ensure_ascii=False), json.dumps(barn, ensure_ascii=False))
    if kind.startswith("export: "):
        return (f"{kind}: {json.dumps(finding['counts'])}", "export of the same world", json.dumps(finding["records"]))
    if kind == "barn-form task":
        return (f"{len(finding['tasks'])} task(s) kept in Barn's frame form",
                "cannot load a task in Barn's frame form",
                json.dumps(finding["tasks"], ensure_ascii=False))
    if kind == "toast refused the file":
        return ("Toast refused the file", f"exit {finding['exit']}: {json.dumps(finding['log'])}", "wrote it")
    if kind == "toast repaired the file":
        return ("Toast repaired the file while loading it", json.dumps(finding["log"]), "wrote it")
    if kind == "task counts":
        return ("task counts differ", f"{case['tasks'].get('toast read')}", json.dumps(case["tasks"]))
    return (kind, "", json.dumps(finding))


def divergence_section(failed: list[dict]) -> list[str]:
    """Each failed world in the form scripts/fuzz_report.py reads from
    scripts/fuzz_differential.py's report: the world's origin, choices and
    source, then one toast and one barn line."""
    if not failed:
        return []
    lines = [f"## divergence ({len(failed)})", ""]
    for case in failed:
        summary, toast, barn = finding_lines(case)
        lines += [f"### {case['name']} `{case['origin']}`", "",
                  f"- choices (hex): `{case.get('choices', '')}`",
                  f"- findings: {', '.join(f['kind'] for f in case['findings'])}; {summary}",
                  # scripts/fuzz_report.py opens one issue per class.
                  f"- signature: {', '.join(sorted({f['kind'] for f in case['findings']}))}",
                  f"- written file: {case['file']['size']} bytes, sha256 `{case['file']['sha256']}`",
                  "", "```moo", case["source"].strip("\n"), "```", "",
                  f"- toast: {toast}", f"- barn: {barn}", ""]
    return lines


def load_worlds(dirs: list[Path]) -> list[dict]:
    """Each choice record of SEEDS and then of dirs, rendered as a world:
    {"origin", "choices", "source"} or {"origin", "error"}. A seed's origin
    is its file name, so its report signature is the same every cycle."""
    paths = []
    for directory in [SEEDS, *dirs]:
        if not directory.is_dir():
            print(f"corpus directory missing: {directory}", file=sys.stderr)
            continue
        paths += [str(p.resolve()) for p in sorted(directory.iterdir()) if p.is_file()]
    rendered = render_choices(paths, "toast-world")
    return [{"origin": f"seed:{Path(p).name}" if Path(p).parent == SEEDS.resolve() else p, **rendered[p]}
            for p in paths]


# database mode creates this file in --out just before any engine reads the
# database. Until it exists nothing has read players' data, so a failure's own
# text is safe to print; after it, only its type is (failure_line).
DATA_READ_MARKER = "data-read-started"


def failure_line(error: BaseException, data_read: bool) -> str:
    """The fixed-text line a harness failure prints on stdout."""
    if not data_read:
        return f"- harness failure before the database was read: {type(error).__name__}: {error}"
    return f"- harness failure after the engines began reading the database: {type(error).__name__} (message not shown)"


def preflight(args) -> list[str]:
    """database mode's inputs that are missing, as fixed text with paths
    (which the caller chose) and no contents."""
    problems = []
    if not args.path.is_file():
        problems.append(f"input database {args.path} is not a file")
    if args.exporter and not args.exporter.is_file():
        problems.append(f"--exporter {args.exporter} is not a file")
    if args.barn_linux and not args.barn_linux.is_file():
        problems.append(f"--barn-linux {args.barn_linux} is not a file")
    if os.name != "nt" and not Path(args.toast).is_file():
        problems.append(f"--toast {args.toast} is not a file")
    return problems


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = ap.add_subparsers(dest="mode", required=True)
    worlds_cmd = sub.add_parser("worlds", help="generated worlds from choice corpora and the built-in seeds")
    worlds_cmd.add_argument("corpus", type=Path, nargs="*", help="Go fuzz corpus directories of choice records")
    # Test_conf.db is the stock oracle manifest's fixture (fuzz_differential.py --db).
    worlds_cmd.add_argument("--db", type=Path, default=REPO / "Test_conf.db", help="database each world starts from")
    worlds_cmd.add_argument("--minutes", type=float, help="start no new world after this many minutes")
    worlds_cmd.add_argument("--seed", default="", help="order the corpus worlds by sha256(seed + origin); the nightly passes its run id")
    database_cmd = sub.add_parser("database", help="one existing database; prints counts only")
    database_cmd.add_argument("path", type=Path)
    database_cmd.add_argument("--toast-loadable", action="store_true",
                              help="compare the input world with its Toast-loadable conversion")
    for cmd in (worlds_cmd, database_cmd):
        cmd.add_argument("--toast", default=TOAST, help="Toast binary (path inside WSL on Windows)")
        cmd.add_argument("--promote-numbers", action="store_true",
                         help="the Toast build promotes numbers, as the one the live game runs does; start Barn that way")
        cmd.add_argument("--barn-linux", type=Path, help="prebuilt linux barn (default: cross-compile now)")
        cmd.add_argument("--exporter", type=Path, metavar="DB",
                         help="also compare the worlds' own exports, with the exporter this Mongoose save holds")
        cmd.add_argument("--out", type=Path, default=REPO / ".tmp" / "toast_reads_barn_db")
    args = ap.parse_args()
    if args.mode != "database":
        return run(args)
    # Every failure is printed on stdout as fixed text: in full until an
    # engine reads the database, by type only after.
    problems = preflight(args)
    for problem in problems:
        print(f"- harness failure before the database was read: {problem}")
    if problems:
        return 2
    try:
        return run(args)
    except Exception as error:  # noqa: BLE001 -- every failure gets a printed reason
        print(failure_line(error, (args.out / DATA_READ_MARKER).exists()))
        return 2


def run(args) -> int:
    args.out.mkdir(parents=True, exist_ok=True)
    (args.out / DATA_READ_MARKER).unlink(missing_ok=True)
    barn_bin = args.barn_linux or (args.out / "barn_linux")
    if not args.barn_linux:
        build_barn_linux(barn_bin)
    ident = run_wsl(f"set -euo pipefail; sha256sum {args.toast} | cut -d' ' -f1; {args.toast} -v 2>&1 || true", 60)
    toast_sha, toast_version = (ident.stdout.splitlines() + ["", ""])[:2]
    if ident.returncode != 0 or not toast_version.startswith("ToastStunt version "):
        # Toast's own identification, before any database is read.
        print(f"- harness failure before the database was read: cannot identify toast binary: "
              f"{ident.stdout.strip()} {ident.stderr.strip()}")
        return 2
    header = [f"- toast binary: `{args.toast}` sha256 `{toast_sha}` version `{toast_version}`",
              f"- barn binary sha256 `{sha256(barn_bin)}`"]
    if args.mode == "database":
        return database_main(args, barn_bin, header)
    return worlds_main(args, barn_bin, header)


def order_worlds(worlds: list[dict], seed: str) -> list[dict]:
    """The built-in seeds in their own order, then the corpus worlds in the
    order sha256(seed + origin) gives."""
    builtin = [w for w in worlds if w["origin"].startswith("seed:")]
    corpus = [w for w in worlds if not w["origin"].startswith("seed:")]
    corpus.sort(key=lambda w: hashlib.sha256((seed + w["origin"]).encode()).hexdigest())
    return builtin + corpus


def worlds_main(args, barn_bin: Path, header: list[str]) -> int:
    checker = build_world_checker(args.out)
    deadline = None if args.minutes is None else time.monotonic() + args.minutes * 60
    worlds = order_worlds(load_worlds(args.corpus), args.seed)
    exporter = read_exporter(args.exporter, barn_bin) if args.exporter else None
    cases, failed, errors = [], [], []
    ran = 0
    for index, world in enumerate(worlds, 1):
        if deadline is not None and ran and time.monotonic() >= deadline:
            break
        ran += 1
        key = "W%05d" % index
        if "source" not in world:
            errors.append(f"{key} {world['origin']}: {world.get('error')}")
            continue
        print(f"==> {key} {world['origin']}", file=sys.stderr)
        case = run_case(key, args.db, args.out / key, barn_bin, args.toast, world["source"], checker,
                        exporter=exporter, promote_numbers=args.promote_numbers)
        case.update(world)
        cases.append(case)
        if case.get("error"):
            errors.append(f"{key} {world['origin']}: {case['error']}")
        elif case["findings"]:
            failed.append(case)
    compared = sum(1 for c in cases if not c.get("error"))
    # Outside the f-string: Python before 3.12 (the runners' python3 is 3.11)
    # rejects a backslash in an f-string expression.
    unicode_worlds = sum(1 for c in cases if re.search(r"[^\x00-\x7f]", c["source"]))
    incomplete = sum(c.get("setup", {}).get("status") == "incomplete" for c in cases)
    status = 1 if failed else 2 if errors or not compared else 0
    outcome = {0: "success", 1: "divergence", 2: "inconclusive"}[status]
    report = ["# Toast reads Barn-written databases", "",
              f"- outcome: {outcome}", f"- worlds: {len(worlds)}; ran: {ran} (seed {args.seed!r}, minutes {args.minutes}); "
              f"compared: {compared}; failed: {len(failed)}",
              f"- incomplete setups: {incomplete}",
              f"- harness errors: {json.dumps(errors)}",
              f"- unicode worlds (a string above 127): {unicode_worlds}",
              f"- base database: `{args.db}` sha256 `{sha256(args.db)}`", *header, ""]
    text = "\n".join(report + divergence_section(failed))
    (args.out / "report.md").write_text(text, encoding="utf-8")
    (args.out / "results.json").write_text(json.dumps({"summary": {"outcome": outcome, "worlds": len(worlds),
                                                                   "ran": ran, "seed": args.seed,
                                                                   "minutes": args.minutes, "compared": compared, "failed": len(failed),
                                                                   "incomplete": incomplete, "errors": errors},
                                                       "cases": cases}, indent=2, ensure_ascii=False),
                                           encoding="utf-8")
    print(text)
    return status


def database_main(args, barn_bin: Path, header: list[str]) -> int:
    """Counts only: nothing from the database's contents is printed or kept
    outside args.out's case directory."""
    formats = go_formats()  # before the long run, so a failure here costs nothing
    (args.out / DATA_READ_MARKER).touch()
    # A save compared with its own exporter needs nothing installed.
    exporter = None
    if args.exporter:
        exporter = [] if args.exporter.samefile(args.path) else read_exporter(args.exporter, barn_bin)
    case = run_case("database", args.path, args.out / "case", barn_bin, args.toast, None,
                    toast_loadable=args.toast_loadable, exporter=exporter, promote_numbers=args.promote_numbers)
    lines = ["# Toast reads the Barn-written checkpoint of one database", "",
             f"- input: {args.path.stat().st_size} bytes, sha256 `{sha256(args.path)}`"]
    if "file" in case:
        lines.append(f"- written by Barn: {case['file']['size']} bytes, sha256 `{case['file']['sha256']}`")
        for reader, copy in case.get("copies", {}).items():
            lines.append(f"- {reader} loaded a copy: {copy['size']} bytes, sha256 `{copy['sha256']}`")
    counts: dict = {"object headers": case.get("object headers"), "objects": case.get("objects"), "records compared": case.get("records"),
                    "tasks": case.get("tasks"), "toast repairs": case.get("toast_repairs")}
    if "exports" in case:
        counts["exports"] = case["exports"]
    if args.toast_loadable:
        counts["tasks omitted for Toast"] = case.get("omitted")
    for finding in case["findings"]:
        if finding["kind"] == "walk":
            counts["differing records"] = finding["counts"]
        elif finding["kind"].startswith("export: "):
            counts["exports"][finding["kind"].removeprefix("export: ")]["different"] = finding["counts"]
        elif finding["kind"] == "barn-form task":
            reasons: dict[str, int] = {}
            for task in finding["tasks"]:
                reason = public_reason(task["reason"], formats)
                reasons[reason] = reasons.get(reason, 0) + 1
            counts["tasks in Barn's frame form"] = reasons
        elif finding["kind"] == "toast refused the file":
            counts["toast refused the file"] = f"exit {finding['exit']}"
    error = case.get("error")
    status = 2 if error else 1 if case["findings"] else 0
    outcome = {0: "success", 1: "divergence", 2: "inconclusive"}[status]
    lines += [f"- outcome: {outcome}", f"- findings: {json.dumps([f['kind'] for f in case['findings']])}",
              f"- harness error: {json.dumps(error)}", *header, "", "```json",
              json.dumps(counts, indent=2), "```"]
    text = "\n".join(lines)
    (args.out / "report.md").write_text(text, encoding="utf-8")
    (args.out / "results.json").write_text(json.dumps({"summary": {"outcome": outcome, **counts}}, indent=2),
                                           encoding="utf-8")
    print(text)
    return status


if __name__ == "__main__":
    sys.exit(main())
