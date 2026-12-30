#!/usr/bin/env python3
"""Differential micro-benchmark: Barn vs Toast, both in-process, timed inside MOO.

Runs the same workload corpus through two batch lanes without client sockets
or logins. Barn runs each input as an emergency-mode runtime task.

  * Toast: WSL emergency mode (``moo -e in.db out.db < script``), one ``;EXPR``
    per line, run as the database wizard.
  * Barn:  ``barn eval --file`` (Linux cross-build, run inside the same WSL
    distribution so both engines share an OS and allocator story).

Each workload is wrapped as::

    {"K0007", ftime(1), eval("<workload>"), ftime(1)}

so the duration is measured by the engine's own monotonic clock -- process
startup, database load, and output parsing fall out.  ``eval`` returns
``{1, value}``; the two engines' values are compared as a free correctness
check.  A preamble raises ``$server_options`` tick/second limits and calls
``load_server_options()`` on both engines before any timed line.

Usage:
    python scripts/bench_differ.py                     # built-in workloads
    python scripts/bench_differ.py --repeats 7 --out experiments/bench-YYYYMMDD
    python scripts/bench_differ.py --corpus my.txt     # one statement list per
                                                       # line; ``name: code``
                                                       # or bare code; ``##``
                                                       # comments

Output: a markdown table (stdout + ``<out>/report.md``) sorted by Barn/Toast
ratio, raw engine transcripts, and ``<out>/results.json``.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import re
import statistics
import subprocess
import sys
import time
from pathlib import Path

REPO = Path(__file__).resolve().parent.parent
TESTDB = Path("C:/Users/Q/code/moo-conformance-tests/src/moo_conformance/_db/Test.db")
TOAST = "/root/src/toaststunt/build-release/moo"
# On the Windows workstation both lanes run inside WSL Debian; on Linux (the
# self-hosted runners are already inside that distribution) they run directly.
WSL = ["wsl", "-d", "Debian", "-u", "root", "--exec", "bash", "-lc"] if os.name == "nt" else ["bash", "-lc"]

# Same ten workloads as moo-conformance-tests/bench/bench.py so the two
# harnesses can be cross-checked.
BUILTIN_WORKLOADS = [
    ("noop", "return 0;"),
    ("int_arith_5M", "x = 0; for i in [1..5000000]; x = x + i; endfor; return x;"),
    ("float_arith_5M", "x = 0.0; for i in [1..5000000]; x = x + 1.5; endfor; return x > 0.0;"),
    ("string_concat_50k", 's = ""; for i in [1..50000]; s = s + "x"; endfor; return length(s);'),
    ("list_append_30k", "l = {}; for i in [1..30000]; l = {@l, i}; endfor; return length(l);"),
    (
        "list_index_1M",
        "l = {}; for i in [1..1000]; l = {@l, i}; endfor; "
        "x = 0; for i in [1..1000000]; x = l[1 + (i % 1000)]; endfor; return x;",
    ),
    ("builtin_tostr_1M", "n = 0; for i in [1..1000000]; n = n + length(tostr(i)); endfor; return n;"),
    ("prop_access_1M", "n = #0; x = 0; for i in [1..1000000]; x = typeof(n.name); endfor; return x;"),
    ("builtin_abs_200k", "x = 0; for i in [1..200000]; x = x + abs(-i); endfor; return x;"),
    ("nested_loop_2500x2500", "c = 0; for i in [1..2500]; for j in [1..2500]; c = c + 1; endfor; endfor; return c;"),
]

PREAMBLE = (
    'try add_property($server_options, "fg_ticks", 2000000000, {$server_options.owner, "r"}); '
    "except (ANY) endtry "
    'try add_property($server_options, "fg_seconds", 30000, {$server_options.owner, "r"}); '
    "except (ANY) endtry "
    "$server_options.fg_ticks = 2000000000; $server_options.fg_seconds = 30000; "
    "return load_server_options();"
)

RESULT_RE = re.compile(r'=> \{"(K\d{4})", ([0-9.eE+-]+), (.*), ([0-9.eE+-]+)\}$')


def moo_str(s: str) -> str:
    return '"' + s.replace("\\", "\\\\").replace('"', '\\"') + '"'


def probe(key: int, code: str) -> str:
    return '{"K%04d", ftime(1), eval(%s), ftime(1)}' % (key, moo_str(code))


def to_wsl(p: Path) -> str:
    p = p.resolve()
    if os.name != "nt":
        return p.as_posix()
    return "/mnt/" + p.drive[0].lower() + p.as_posix()[2:]


def sha256(p: Path) -> str:
    h = hashlib.sha256()
    with open(p, "rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def load_corpus(path: Path) -> list[tuple[str, str]]:
    out = []
    for n, line in enumerate(path.read_text(encoding="utf-8").splitlines(), 1):
        line = line.strip()
        if not line or line.startswith("##"):
            continue
        m = re.match(r"^([A-Za-z0-9_.-]+):\s+(.*)$", line)
        if m:
            out.append((m.group(1), m.group(2)))
        else:
            out.append(("L%04d" % n, line))
    return out


def build_barn_linux(dest: Path) -> None:
    env = dict(os.environ, GOOS="linux", GOARCH="amd64", GOAMD64="v3", CGO_ENABLED="0")
    subprocess.run(["go", "build", "-o", str(dest), "./cmd/barn"], cwd=REPO, env=env, check=True)


def run_wsl(script: str, timeout: int, *, stdout=subprocess.PIPE, stderr=subprocess.PIPE) -> subprocess.CompletedProcess:
    return subprocess.run(WSL + [script], stdout=stdout, stderr=stderr, text=True, encoding="utf-8",
                          errors="replace", timeout=timeout)


def write_inputs(path: Path, lines: list[str], lane: str) -> None:
    """One input per line; Toast's emergency mode also gets "quit"."""
    path.write_text("".join(line + "\n" for line in lines) + ("quit\n" if lane == "toast" else ""),
                    encoding="utf-8", newline="\n")


# Seconds coreutils timeout waits after SIGTERM before SIGKILL. Toast does not
# exit on SIGTERM while a task runs, so a stuck probe needs the SIGKILL.
KILL_GRACE = 5


def lane_scripts(db: Path, barn_bin: Path, toast: str, barn_in: Path, toast_in: Path,
                 bound: int | None = None, *, barn_flight_recorder: bool = False,
                 barn_promote_numbers: bool = False, keep_file: tuple[str, Path] | None = None) -> dict[str, str]:
    """The shell script that runs each engine over its input file on a private
    copy of db. With bound, coreutils timeout kills the engine after that many
    seconds; the script then exits 124 (or 137 after SIGKILL) with whatever
    the engine printed. The bound lives in the script because the engine is a
    grandchild of the Python process: killing bash would leave it holding the
    output pipe. keep_file is (name, directory): the file of that name the
    inputs write with file_open() is kept as <directory>/<lane>_<name>."""
    limit = f"timeout -k {KILL_GRACE} {bound} " if bound else ""
    recorder = "--flight-recorder " if barn_flight_recorder else ""
    # Toast fixes numeric promotion when it is compiled; Barn takes it per run.
    promote = "--promote-numbers " if barn_promote_numbers else ""
    # A private directory per lane lets concurrent runs share a machine, and
    # each engine runs in it so relative file and SQLite paths match. Toast
    # creates its listener before emergency mode (server.cc main), so -p 0
    # binds an ephemeral port instead of the default one.
    private = 'set -euo pipefail; d=$(mktemp -d); trap \'rm -rf "$d"\' EXIT; '
    keep = {"toast": "", "barn": ""}
    if keep_file:
        name, directory = keep_file
        private += 'mkdir "$d/files"; '
        keep = {lane: f' && mv "$d/files/{name}" {to_wsl(directory / f"{lane}_{name}")}' for lane in keep}
    return {
        "toast": (
            f'{private}cp {to_wsl(db)} "$d/in.db" && cd "$d" && '
            f'{limit}{toast} -e -p 0 "$d/in.db" "$d/out.db" < {to_wsl(toast_in)}{keep["toast"]}'
        ),
        "barn": (
            f'{private}cp {to_wsl(db)} "$d/in.db" && cp {to_wsl(barn_bin)} "$d/barn" && '
            f'chmod +x "$d/barn" && cd "$d" && {limit}./barn eval --db in.db {promote}--log-dir= '
            f"{recorder}--file {to_wsl(barn_in)}{keep['barn']}"
        ),
    }


def run_lanes(db: Path, barn_bin: Path, toast: str, inputs: list[tuple[str, str]], out: Path,
              timeout: int, *, barn_flight_recorder: bool = False,
              barn_promote_numbers: bool = False) -> dict[str, tuple[str, float]]:
    """Run each (barn input, toast input) line pair through both engines, one
    process per engine, on private copies of db. Returns lane -> (stdout,
    wall seconds) and
    writes the inputs and raw transcripts under out. Toast inputs carry their
    emergency-mode prefix (";" expression, ";;" statements)."""
    barn_in = out / "barn_in.txt"
    write_inputs(barn_in, [b for b, _ in inputs], "barn")
    toast_in = out / "toast_in.txt"
    write_inputs(toast_in, [t for _, t in inputs], "toast")
    lanes = lane_scripts(db, barn_bin, toast, barn_in, toast_in, barn_flight_recorder=barn_flight_recorder,
                         barn_promote_numbers=barn_promote_numbers)
    stdout = {}
    for lane, script in lanes.items():
        print(f"==> running {lane} lane ({len(inputs)} inputs)", file=sys.stderr)
        t0 = time.perf_counter()
        proc = run_wsl(script, timeout)
        wall = time.perf_counter() - t0
        print(f"    {lane}: exit {proc.returncode} in {wall:.1f}s", file=sys.stderr)
        (out / f"{lane}_raw.txt").write_text(
            proc.stdout + "\n--- STDERR ---\n" + proc.stderr, encoding="utf-8")
        if proc.returncode != 0:
            raise RuntimeError(f"{lane} exited {proc.returncode}; see {out / (lane + '_raw.txt')}")
        stdout[lane] = (proc.stdout, wall)
    return stdout


def parse(stdout: str) -> dict[str, tuple[float, str]]:
    """key -> (seconds, value-string). Unparsed/aborted probes are absent."""
    res = {}
    for raw in stdout.splitlines():
        line = re.sub(r"^\(#-?\d+\): ", "", raw.strip())
        m = RESULT_RE.match(line)
        if m:
            res[m.group(1)] = (float(m.group(4)) - float(m.group(2)), m.group(3))
    return res


def git_head() -> str:
    try:
        return subprocess.run(["git", "rev-parse", "--short", "HEAD"], cwd=REPO, capture_output=True,
                              text=True, check=True).stdout.strip()
    except Exception:
        return "unknown"


def fmt_ms(med, mn) -> str:
    return f"{med:.2f} / {mn:.2f}" if med is not None else "-"


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--corpus", type=Path, help="workload file (default: built-in bench.py set)")
    ap.add_argument("--repeats", type=int, default=5)
    ap.add_argument("--out", type=Path, default=REPO / ".tmp" / "bench_differ")
    ap.add_argument("--db", type=Path, default=TESTDB)
    ap.add_argument("--barn-linux", type=Path, help="prebuilt linux barn (default: cross-compile now)")
    ap.add_argument("--barn-flight-recorder", action="store_true", help="enable Barn's Go flight recorder")
    ap.add_argument("--timeout", type=int, default=1800)
    ap.add_argument("--toast", default=TOAST, help=f"WSL path of the Toast binary (default: {TOAST})")
    ap.add_argument("--promote-numbers", action="store_true",
                    help="run Barn with PROMOTE_NUMBERS; pair it with a Toast built with PROMOTE_NUMBERS, "
                         "as Mongoose's is")
    args = ap.parse_args()

    workloads = load_corpus(args.corpus) if args.corpus else BUILTIN_WORKLOADS
    args.out.mkdir(parents=True, exist_ok=True)
    db_sha = sha256(args.db)

    barn_bin = args.barn_linux or (args.out / "barn_linux")
    if not args.barn_linux:
        print("==> cross-compiling barn for linux/amd64", file=sys.stderr)
        build_barn_linux(barn_bin)
    barn_sha = sha256(barn_bin)

    # Interleave repeats so drift/GC noise spreads across workloads.
    order: list[tuple[str, str, str]] = []  # (key, name, code)
    k = 0
    for _ in range(args.repeats):
        for name, code in workloads:
            order.append(("K%04d" % k, name, code))
            k += 1

    probes = [probe(int(key[1:]), code) for key, _, code in order]
    preamble_line = "eval(%s)" % moo_str(PREAMBLE)
    inputs = [(line, ";" + line) for line in [preamble_line] + probes]
    lanes = run_lanes(args.db, barn_bin, args.toast, inputs, args.out, args.timeout,
                      barn_flight_recorder=args.barn_flight_recorder,
                      barn_promote_numbers=args.promote_numbers)
    results = {lane: parse(stdout) for lane, (stdout, _) in lanes.items()}
    wall = {lane: seconds for lane, (_, seconds) in lanes.items()}
    for lane in results:
        print(f"    {lane}: {len(results[lane])}/{len(probes)} probes parsed", file=sys.stderr)

    rows = []
    for name, code in workloads:
        keys = [key for key, n, _ in order if n == name]
        t = [results["toast"][k][0] for k in keys if k in results["toast"]]
        b = [results["barn"][k][0] for k in keys if k in results["barn"]]
        tv = {results["toast"][k][1] for k in keys if k in results["toast"]}
        bv = {results["barn"][k][1] for k in keys if k in results["barn"]}
        row = {
            "name": name, "code": code,
            "toast_ms_median": statistics.median(t) * 1e3 if t else None,
            "toast_ms_min": min(t) * 1e3 if t else None,
            "barn_ms_median": statistics.median(b) * 1e3 if b else None,
            "barn_ms_min": min(b) * 1e3 if b else None,
            "toast_n": len(t), "barn_n": len(b),
            "toast_value": sorted(tv), "barn_value": sorted(bv),
            "values_match": bool(tv) and tv == bv,
            "evals_succeeded": bool(tv and bv) and all(
                value.startswith("{1, ") and value.endswith("}") for value in tv | bv),
        }
        row["ratio"] = (row["barn_ms_median"] / row["toast_ms_median"]
                        if row["toast_ms_median"] and row["barn_ms_median"] else None)
        rows.append(row)
    rows.sort(key=lambda r: -(r["ratio"] or 0))

    hdr = ["workload", "toast ms (med/min)", "barn ms (med/min)", "barn/toast", "n", "values"]
    lines = ["| " + " | ".join(hdr) + " |", "|" + "|".join("---" for _ in hdr) + "|"]
    for r in rows:
        ratio = f"{r['ratio']:.2f}x" if r["ratio"] else "-"
        vals = "match" if r["values_match"] else f"MISMATCH toast={r['toast_value']} barn={r['barn_value']}"
        lines.append(
            f"| {r['name']} | {fmt_ms(r['toast_ms_median'], r['toast_ms_min'])} | "
            f"{fmt_ms(r['barn_ms_median'], r['barn_ms_min'])} | {ratio} | "
            f"{r['toast_n']}/{r['barn_n']} | {vals} |")
    table = "\n".join(lines)

    head = git_head()
    report = "\n".join([
        f"# bench_differ {time.strftime('%Y-%m-%d %H:%M:%S')}",
        "",
        f"- db: `{args.db}` sha256 `{db_sha}`",
        f"- toast: `{args.toast}` (WSL Debian)",
        f"- Barn PROMOTE_NUMBERS: {'on' if args.promote_numbers else 'off'}",
        f"- barn binary: `{barn_bin}` sha256 `{barn_sha}`",
        f"- Barn flight recorder: {'on' if args.barn_flight_recorder else 'off'}",
        f"- driver checkout: `{REPO}` @ {head} (may differ from a supplied binary's source)",
        f"- repeats: {args.repeats} (interleaved); timing = in-MOO ftime(1) bookends around eval()",
        f"- lane wall clock: toast {wall['toast']:.1f}s, barn {wall['barn']:.1f}s",
        "",
        table,
        "",
    ])
    (args.out / "report.md").write_text(report, encoding="utf-8")
    (args.out / "results.json").write_text(json.dumps({
        "db": str(args.db), "db_sha256": db_sha, "barn_sha256": barn_sha, "git_head": head,
        "repeats": args.repeats, "barn_flight_recorder": args.barn_flight_recorder, "rows": rows}, indent=2), encoding="utf-8")
    print(report)
    missing = [r["name"] for r in rows if r["toast_n"] < args.repeats or r["barn_n"] < args.repeats]
    if missing:
        print(f"WARNING: incomplete samples for {missing}; see *_raw.txt", file=sys.stderr)
        return 1
    invalid = [r["name"] for r in rows if not r["values_match"] or not r["evals_succeeded"]]
    if invalid:
        print(f"ERROR: failed evals or mismatched results for {invalid}; see *_raw.txt", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
