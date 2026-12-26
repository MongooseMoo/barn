#!/usr/bin/env python3
"""Barn vs Toast differential run over Go fuzz corpora of MOO source.

Reads Go fuzz corpus files (``go test fuzz v1`` + one value) from the given
directories -- the committed ``testdata/fuzz/<Target>`` inputs and Go's fuzz
cache, which the nightly campaigns fill. A ``string(...)`` value (vm
FuzzSourceExecution, compiler FuzzCompileVerifiable) is the program. A
``[]byte(...)`` value is the choice bytes of a structured target
(FuzzStructured*); ``cmd/moo-fuzz-source --corpus --generator structured-ascii``
decodes it and renders the program with internal/fuzzseed, its string pieces
spelled in ASCII (fuzzseed.ASCIISource), and each row keeps the choice bytes (hex) with
the rendered source. Each directory is one lane with its own counts; a record
neither form decodes is excluded as undecodable. It runs every program through both
engines with bench_differ's lanes (Barn ``eval --file``, Toast emergency mode),
one process per CHUNK programs per engine, each on a fresh copy of the
database and killed by the harness when it outruns its bound (see
run_bounded).  Each program becomes one input line::

    try r = eval("line 1", "line 2"); return {"F00001", r[1] ? "value" | "compile", r[1] ? r[2] | 0};
    except e (ANY) return {"F00001", "raised", e[1], e[2], e[3]}; endtry

so what is compared is whether the program compiles, the value it returns, or
the code, message and value it raises. Probes that can raise host or library
diagnostics compare the error code. Compile errors compare whether compilation
failed. A preamble bounds every input to FG_TICKS ticks and
FG_SECONDS seconds on both engines.  An input that one engine aborts (ticks,
seconds) has no probe result there; those are listed but not compared,
because tick accounting is not claimed to be Toast-exact.  An input the
harness killed (TIMED_OUT) counts as aborted on that engine and is also
listed under ``timeouts`` per engine; one whose engine died of a SIGKILL the
harness did not send (KILLED, the memory limit) is listed under ``killed``
instead, and one Toast panicked on (CRASHED) under ``crashed``; the report
printed to stdout (the public job log) withholds the program of such a row,
which ``<out>/report.md`` keeps.  A recovered Barn panic is always a
divergence.

Exit status: 0 positive completed coverage with no divergence or unknown outcome,
1 divergences (listed in ``<out>/report.md``), 2 inconclusive (zero completed
pairs, one-sided aborts, or malformed/incomplete output). Known both-engine
aborts can coexist with success, but are reported as partial coverage, as can
"toast crashed" rows: Toast panicked where Barn has a result, a Toast bug that
is listed and counted but neither compared nor inconclusive.
"""

from __future__ import annotations

import argparse
import ast
import hashlib
import io
import json
import queue
import re
import subprocess
import sys
import threading
import time
from collections.abc import Iterable, Iterator
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
from bench_differ import (KILL_GRACE, REPO, TOAST, WSL, build_barn_linux, lane_scripts, moo_str,  # noqa: E402
                          run_wsl, to_wsl, write_inputs)

FG_TICKS = 30000
FG_SECONDS = 2

# Each engine process runs the preamble and at most CHUNK probes, and is
# killed once no result record has arrived for PROBE_SECONDS (STARTUP_SECONDS
# before the first), and in any case after STARTUP_SECONDS plus PROBE_SECONDS
# per input. The engines' own limits do not bound every probe: on the pinned
# Toast an empty named while loop (`n = 1; while o (n) endwhile`) never
# reaches a tick or seconds check (issue #668). Every probe that ends ends
# within FG_SECONDS, so a killed process was stuck on the probe after its
# last record. That probe is recorded as TIMED_OUT and the chunk restarts
# without it, replaying the probes before it so the rest see the same
# database state.
CHUNK = 20
PROBE_SECONDS = 10
STARTUP_SECONDS = 30
# coreutils timeout's exit status after it killed the engine.
TIMEOUT_EXITS = (124, 137)
# Not a line either engine prints, nor one RECORD_START begins.
TIMED_OUT = "** timed out: the harness killed the engine **"
# Exit 137 before the bound with no kill from the harness: the engine died of
# a SIGKILL from elsewhere. On the fuzz guest that is the kernel's OOM killer
# at the listener's 12 GiB MemoryMax (2026-11-14: Barn at 12.1 GB anon-rss on
# `while n (l + E_NACC + n + n) endwhile`, whose list doubles each pass).
KILLED = "** killed: by a signal the harness did not send (memory limit) **"
# Toast's panic() dumps the database and calls abort(), so the lane shell
# exits 134 with "*** PANIC:" in its log (run 43806699303: "Caught signal 11"
# on `while o (`url_encode("a ") ! ANY'[2147483648..n + n] ? n | n)
# endwhile`). The pinned Toast is the oracle and is not ours to fix, so the
# probe after its last record is recorded and the chunk restarts without it.
TOAST_PANIC_EXIT = 134
TOAST_PANIC = "*** PANIC:"
CRASHED = "** crashed: Toast panicked and aborted **"
ABORTED = ("=> *Aborted*", TIMED_OUT, KILLED, CRASHED)
# Barn's record for a probe it aborted on ticks or seconds, where Toast prints
# "=> *Aborted*": the eval tool prints "Error: " + code for a task that did not
# complete (internal/dbtool/dbtool.go resultLine), and the tick and seconds
# aborts (vm/vm.go tickLimitResult, secondsLimitResult) leave the VM loop past
# every except clause with E_MAXREC. Every other E_MAXREC (frame depth, a
# builtin's, raise()) is caught by the probe's `except e (ANY)` and printed as a
# "raised" record, so on Barn this line is only that abort. Toast prints
# "=> *Aborted*" for an uncaught error too (server.cc emergency_mode), so it has
# no separate line to keep apart.
BARN_ABORTED = ABORTED + ("Error: E_MAXREC",)
# Toast's emergency mode never resumes a suspended task, and Barn does. Where
# Barn then finishes, its result has nothing to be compared with and the row
# stays "unknown"; where Barn was aborted too (`while (1) yin(); endwhile` runs
# for ever on both), neither engine finished.
TOAST_UNFINISHED = ABORTED + ("=> *Suspended*",)
# barn is a public repository and its job log is public: a program the pinned
# Toast crashes on stays out of the printed report until the Toast fix lands.
# report.md and results.json, in the run's artifact, keep it.
WITHHELD_SOURCE = ("(program withheld from the public job log because Toast crashed on it; "
                   "report.md and results.json in the run's artifact have it)")

DEFERRED_COMPARISONS = {
    "b594964e16a6b933676a449a39e87c920aa0d86ae1682bca0100ea546b9e0fbd",
    "0a6ccdc333f500419bbcf3364ae9183153e0365bdd3159309a68f7748df268cd",
}

def preamble(ticks: int, seconds: int, options: dict[str, int | float] | None = None) -> str:
    """The first input: bound every later input to ticks and seconds, and
    set any other $server_options number in options."""
    settings = {"fg_ticks": ticks, "fg_seconds": seconds, **(options or {})}
    names = ", ".join(f'"{name}"' for name in settings)
    return (f'for p in ({{{names}}}) '
            "try add_property($server_options, p, 0, {$server_options.owner, \"r\"}); except (ANY) endtry endfor "
            + "".join(f"$server_options.{name} = {value}; " for name, value in settings.items())
            + "return load_server_options();")


PREAMBLE = preamble(FG_TICKS, FG_SECONDS)

# Toast reads each emergency-mode line with fgets into a 4096-byte buffer
# (src/dependencies/linenoise.c LINENOISE_MAX_LINE); a longer line would be
# split into two commands.
MAX_LINE = 4000

# Programs naming these are not compared, each for the reason given: their
# results legitimately differ between two runs or two engines.
EXCLUDED_CALLS = {
    # Wall clock and randomness.
    "time": "clock", "ctime": "clock", "ftime": "clock",
    "random": "randomness", "frandom": "randomness", "random_bytes": "randomness",
    "reseed_random": "randomness", "salt": "randomness",
    # Task identity, limits and scheduling: ids and remaining budgets are
    # per-process counters; suspension needs a scheduler neither lane runs.
    "task_id": "task identity", "queued_tasks": "task identity", "kill_task": "task identity",
    "resume": "task identity", "suspend": "scheduler", "read": "scheduler",
    "ticks_left": "tick budget", "seconds_left": "tick budget",
    "queue_info": "task identity", "task_stack": "task identity", "finished_tasks": "task identity",
    # Process and memory facts of the engine, not MOO semantics.
    "memory_usage": "engine memory", "value_bytes": "engine memory", "object_bytes": "engine memory",
    "db_disk_size": "engine memory", "server_version": "engine identity", "usage": "engine memory",
    # Toast reports verb-cache counters and bucket occupancy. Barn reports
    # clear and miss counts for its current interval. PCRE cache statistics
    # reflect earlier pattern lookups, so they depend on each engine's history.
    "verb_cache_stats": "engine cache", "pcre_cache_stats": "engine cache",
    # Whole-process effects that would end or reshape the rest of the run.
    "shutdown": "process effect", "dump_database": "process effect",
    "load_server_options": "process effect",
}
CALL_RE = re.compile(r"\b(" + "|".join(sorted(EXCLUDED_CALLS)) + r")\s*\(")
# These producers can include host or library diagnostics in e[2] or e[3].
# Indirect builtin calls can reach any of the same producers.
HOST_ERROR_DETAIL_CALL = re.compile(
    r"\b(?:call_function|curl|file_\w+|listen|open_network_connection|pcre_\w+|sqlite_\w+)\s*\(",
    re.IGNORECASE,
)
# function_info() with no argument lists every builtin the engine registers.
# Barn registers builtins stock Toast lacks (exclusion's oracle_missing: parse_ast,
# spellcheck, wasm_* ...) and lists them by name, where Toast lists its own in
# registration order (issues #1144, #2205), so the catalog differs by design.
# function_info("name") describes one builtin and stays compared.
CATALOG_CALL = re.compile(r"(?<![:\w$])function_info\s*\(\s*\)")
# crypt() with no salt, or a salt shorter than two characters, hashes with a
# random two-letter salt on both engines (toaststunt src/crypto.cc bf_crypt,
# builtins/crypto.go builtinCrypt); a longer salt is deterministic and compared.
CRYPT_CALL = re.compile(r"(?<![:\w$])crypt\s*\(")
OPENERS = {"(": ")", "[": "]", "{": "}", "`": "'"}


def call_arguments(source: str, start: int) -> list[str] | None:
    """The argument texts of the call whose "(" is at source[start - 1], or
    None when the call is not closed. Strings and nested brackets, including
    the catch expression's backquote and quote, are skipped whole."""
    args, depth, begin, i = [], [], start, start
    while i < len(source):
        c = source[i]
        if c == '"':
            i += 1
            while i < len(source) and source[i] != '"':
                i += 2 if source[i] == "\\" else 1
        elif depth and c == depth[-1]:
            depth.pop()
        elif c in OPENERS:
            depth.append(OPENERS[c])
        elif c in ")]}":
            if c != ")":
                return None
            args.append(source[begin:i].strip())
            return [a for a in args if a] if len(args) > 1 or args[0] else []
        elif c == "," and not depth:
            args.append(source[begin:i].strip())
            begin = i + 1
        i += 1
    return None


def random_salt_crypt(source: str) -> bool:
    """Whether a crypt() call in source may hash with a random salt."""
    for m in CRYPT_CALL.finditer(source):
        args = call_arguments(source, m.end())
        if args is None or len(args) < 2 or any(a.startswith("@") for a in args):
            return True
        salt = args[1]
        if re.fullmatch(r'"(?:[^"\\]|\\.)*"', salt) and len(ast.literal_eval(salt)) < 2:
            return True
    return False


# fork returns a task id; $server_options changes the preamble's bounds.
WORD_RE = re.compile(r"\b(fork|server_options)\b")
# Every builtin an engine registers, as one input line (without Toast's ";;").
FUNCTION_NAMES = "r = {}; for f in (function_info()) r = {@r, f[1]}; endfor return r;"


def engine_builtins(lane: str, db: Path, barn_bin: Path, toast: str, out: Path) -> list[str]:
    """The sorted names of every builtin the lane's engine registers. The
    transcript is kept as <out>/<lane>_function_info.txt."""
    path = out / f"{lane}_function_info_in.txt"
    write_inputs(path, [(";;" if lane == "toast" else "") + FUNCTION_NAMES], lane)
    proc = run_wsl(lane_scripts(db, barn_bin, toast, path, path, 60)[lane], 120)
    (out / f"{lane}_function_info.txt").write_text(f"exit {proc.returncode}\n{proc.stdout}\n--- STDERR ---\n"
                                                   f"{proc.stderr}", encoding="utf-8")
    lines = [line for line in proc.stdout.splitlines() if line.startswith("=> {")]
    if proc.returncode != 0 or len(lines) != 1:
        raise RuntimeError(f"function_info() on {lane} exited {proc.returncode} with {len(lines)} result lines")
    names = re.findall(r'"([a-z_0-9]+)"', lines[0])
    if not names:
        raise RuntimeError(f"function_info() on {lane} named no builtins")
    return sorted(set(names))


def oracle_missing_re(names) -> re.Pattern | None:
    """A builtin call (not a verb call, `:name(`) of any of names."""
    names = sorted(names)
    return re.compile(r"(?<![:\w$])(" + "|".join(names) + r")\s*\(") if names else None

RESULT_RE = re.compile(r'=> \{"(F\d{5})", "(value|compile|raised)", (.*)\}', re.DOTALL)
# Lines that begin one record of engine output. Any other line continues the
# record before it (a printed string can hold a newline) or, before the first
# record, is Toast's banner. Barn's eval --file prints one record per input
# (dbtool.EvalFile), plus "-- skipped" for the empty last line; Toast prints
# one "=> ..." per input (server.cc emergency_mode), notify() output as
# "#N <- ..." (server.cc emergency_notify), and "Bye." on quit.
RECORD_START = re.compile(r"(=> |Error: |Compile error: |-- skipped|#-?\d+ <- |\*\* \d+ errors during parsing|Bye\.)")
NOT_A_RESULT = re.compile(r"(-- skipped|#-?\d+ <- |Bye\.)")
# Toast's emergency mode looks for a wizard before each prompt; once a probe
# recycles or de-wizards it (recycle(#3)), it prints these lines and goes on as
# another object (server.cc emergency_mode). They belong to no probe's record.
TOAST_WIZARD_BANNER = re.compile(r"\*\* (Object #-?\d+ is not a wizard\.\.\.|No objects in database; created #-?\d+\."
                                 r"|No wizards in database; wizzed #-?\d+\.|Now running emergency commands as #-?\d+ \.\.\.)$")


def decode_corpus_file(data: bytes) -> str | None:
    """Return the single string value of a Go fuzz corpus file, or None when
    the file is not one string value."""
    lines = data.decode("ascii", errors="replace").splitlines()
    if len(lines) != 2 or lines[0] != "go test fuzz v1":
        return None
    m = re.fullmatch(r'string\(("(?:[^"\\]|\\.)*")\)', lines[1])
    if not m:
        return None
    # Go writes the value with strconv.Quote. For ASCII text its escapes
    # (\a \b \f \n \r \t \v \\ \" \xNN) are Python's too; a \u, \U or \x80+
    # escape means non-ASCII text, which exclusion() drops, so keep it as
    # Python decodes it.
    return ast.literal_eval(m.group(1))


def is_choices_record(data: bytes) -> bool:
    """Whether a Go fuzz corpus file holds one []byte value, the choice
    encoding of the structured targets (internal/fuzzseed)."""
    lines = data.decode("utf-8", errors="replace").splitlines()
    return len(lines) == 2 and lines[0] == "go test fuzz v1" and lines[1].startswith("[]byte(")


def render_choices(paths: list[str], generator: str = "structured-ascii") -> dict[str, dict[str, str]]:
    """Path -> {"choices": hex, "source": MOO} or {"error": text} for each
    structured corpus file, decoded and rendered by cmd/moo-fuzz-source, the
    one owner of the choice encoding and of the generated program, with the
    named generator (its --generator)."""
    if not paths:
        return {}
    # The differential's default, structured-ascii, spells the structured
    # generator's one non-ASCII string piece in ASCII from the same choices;
    # exclusion() drops non-ASCII source, and about nine in ten structured
    # programs have that piece.
    proc = subprocess.run(["go", "run", "./cmd/moo-fuzz-source", "--corpus", "--generator", generator], cwd=REPO,
                          input="".join(path + "\n" for path in paths), capture_output=True,
                          text=True, encoding="utf-8", check=True)
    rendered = {}
    for line in proc.stdout.splitlines():
        record = json.loads(line)
        rendered[record.pop("path")] = record
    if sorted(rendered) != sorted(paths):
        raise RuntimeError(f"moo-fuzz-source rendered {len(rendered)} of {len(paths)} structured records")
    return rendered


def exclusion(source: str, oracle_missing: re.Pattern | None = None) -> str | None:
    """Why a program is not compared, or None. oracle_missing matches calls
    of builtins Barn has and the Toast oracle does not: Toast refuses to
    compile such a program, so there is nothing to compare (run 45396507340:
    396 of 722 divergences called parse_ast, validate_ast, unparse_ast,
    verb_ast or spellcheck, which stock Toast lacks)."""
    if hashlib.sha256(source.encode("utf-8")).hexdigest() in DEFERRED_COMPARISONS:
        return "deferred comparison"
    # Barn strings are Unicode by design and Toast strings are bytes, so
    # non-ASCII input diverges on purpose. Control characters other than tab
    # and newline cannot travel on one emergency-mode line.
    if any(ord(c) > 0x7E or (ord(c) < 0x20 and c not in "\t\n") for c in source):
        return "non-ASCII or control character"
    m = CALL_RE.search(source)
    if m:
        return f"{m.group(1)}(): {EXCLUDED_CALLS[m.group(1)]}"
    m = oracle_missing.search(source) if oracle_missing else None
    if m:
        return f"{m.group(1)}(): not a builtin of the Toast oracle"
    if CATALOG_CALL.search(source):
        return "function_info(): builtin catalog"
    if random_salt_crypt(source):
        return "crypt(): random salt"
    m = WORD_RE.search(source)
    if m:
        return m.group(1)
    return None


def probe(key: str, source: str) -> str:
    # Toast runs threaded builtins (sort, all_members, sqlite_*) through
    # background_thread (background.cc), which suspends the task while the
    # activation's thread mode is on, as it is for every eval activation
    # (execute.cc DEFAULT_THREAD_MODE). Toast's emergency mode never resumes
    # a suspended task and prints "=> *Suspended*", where Barn resumes it with
    # a fresh budget, so a loop calling sort() ran on Barn until the harness
    # killed it (run 50583178031: 91 such probes). With thread mode off both
    # engines run the work inline and the probe is compared.
    lines = ", ".join(moo_str(line) for line in ["set_thread_mode(0);", *source.split("\n")])
    exception = "e[1]" if HOST_ERROR_DETAIL_CALL.search(source) else "e[1], e[2], e[3]"
    return (f'try r = eval({lines}); return {{"{key}", r[1] ? "value" | "compile", r[1] ? r[2] | 0}}; '
            f'except e (ANY) return {{"{key}", "raised", {exception}}}; endtry')


def results(stdout: str) -> list[str]:
    """One engine's result record per input, in input order."""
    return list(iter_results(io.StringIO(stdout)))


def iter_results(lines: Iterable[str]) -> Iterator[str]:
    """Read physical lines with their endings, retaining just one logical record."""
    record: list[str] = []
    for line in lines:
        if TOAST_WIZARD_BANNER.match(line.rstrip("\n")):
            continue
        if RECORD_START.match(line):
            if record:
                yield "".join(record).rstrip("\n")
            record = [] if NOT_A_RESULT.match(line) else [line]
        elif record:
            record.append(line)
    if record:
        yield "".join(record).rstrip("\n")


def outcome(key: str, record: str | None) -> str | None:
    """Return a completed probe's result, including any exception details."""
    m = RESULT_RE.fullmatch(record or "")
    return f"{m.group(2)} {m.group(3)}" if m and m.group(1) == key else None


def result_class(result: str) -> str:
    """An outcome() string without its value: 'value', 'compile', or 'raised'
    with the error code. A divergence's class is its two engines' classes."""
    kind, _, rest = result.partition(" ")
    return f"raised {rest.split(' ', 1)[0].removesuffix(',')}" if kind == "raised" else kind


def divergence_class(toast: str, barn: str, producer: str | None = None) -> str:
    """A divergence's class: its two engines' result classes and, for two
    differing values, the builtin or operator that produced the difference
    (value_producers). scripts/fuzz_report.py opens one issue per class."""
    text = f"toast {result_class(toast)} / barn {result_class(barn)}"
    return f"{text} from {producer}" if producer else text


def value_producers(rows: list[dict]) -> dict[str, str]:
    """Key -> producer for each divergence where both engines returned a
    value: the builtin or operator of the program that produced the part
    where the two values differ, or "unattributed".
    ``cmd/moo-fuzz-source --attribute`` decides it from the parsed source
    and the two printed values. Without it every wrong value shared one
    class, so after the first issue (#1144) new ones only commented there."""
    pairs = [row for row in rows if row["kind"] == "divergence"
             and result_class(row["toast"]) == "value" and result_class(row["barn"]) == "value"]
    if not pairs:
        return {}
    lines = "".join(json.dumps({"source": row["source"], "toast": row["toast"].partition(" ")[2],
                                "barn": row["barn"].partition(" ")[2]}) + "\n" for row in pairs)
    proc = subprocess.run(["go", "run", "./cmd/moo-fuzz-source", "--attribute"], cwd=REPO, input=lines,
                          capture_output=True, text=True, encoding="utf-8", check=True)
    answers = [json.loads(line)["producer"] for line in proc.stdout.splitlines()]
    if len(answers) != len(pairs):
        raise RuntimeError(f"moo-fuzz-source --attribute answered {len(answers)} of {len(pairs)} divergences")
    return {row["key"]: producer for row, producer in zip(pairs, answers)}


def run_streaming(script: str, timeout: int, kill: str, startup: int,
                  probe_timeout: int) -> subprocess.CompletedProcess:
    """run_wsl(script, timeout), except that once no result record has
    arrived for probe_timeout seconds (startup before the first record) it
    runs the shell command kill and collects what the script printed.
    The result's harness_killed says whether kill was run."""
    lines: queue.Queue = queue.Queue()
    stderr: list[str] = []
    stdout: list[str] = []
    with subprocess.Popen(WSL + [script], stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True,
                          encoding="utf-8", errors="replace") as proc:
        def read_stdout():
            for line in proc.stdout:
                lines.put(line)
            lines.put(None)

        threading.Thread(target=read_stdout, daemon=True).start()
        err_reader = threading.Thread(target=lambda: stderr.append(proc.stderr.read()), daemon=True)
        err_reader.start()
        deadline = time.monotonic() + timeout
        stall_at = time.monotonic() + startup
        stalled = False
        while True:
            try:
                line = lines.get(timeout=max(0, min(deadline, stall_at) - time.monotonic()))
            except queue.Empty:
                run_wsl(kill, 60)
                if time.monotonic() >= deadline:
                    proc.kill()
                    raise subprocess.TimeoutExpired(proc.args, timeout, "".join(stdout))
                stalled, stall_at = True, deadline
                continue
            if line is None:
                break
            stdout.append(line)
            if not stalled and RECORD_START.match(line) and not NOT_A_RESULT.match(line):
                stall_at = time.monotonic() + probe_timeout
        proc.wait()
        err_reader.join()
    result = subprocess.CompletedProcess(proc.args, proc.returncode, "".join(stdout), "".join(stderr))
    result.harness_killed = stalled
    return result


def engine_runner(db: Path, barn_bin: Path, toast: str, out: Path, probe_timeout: int = PROBE_SECONDS,
                  startup: int = STARTUP_SECONDS):
    """run(lane, lines, bound): one engine process over lines on a private
    copy of db, killed after bound seconds, or sooner once no result record
    has arrived for probe_timeout seconds (startup before the first)."""
    def run(lane: str, lines: list[str], bound: int):
        path = out / f"{lane}_process_in.txt"
        write_inputs(path, lines, lane)
        pid = to_wsl(out / f"{lane}_process.pid")
        # The lane script records its shell's pid. Its child is coreutils
        # timeout, which puts itself and the engine in a process group of its
        # own; killing that group ends both, and the shell then exits 137
        # and removes its private directory.
        kill = f'for c in $(pgrep -P "$(cat {pid})"); do kill -KILL -- "-$c"; done'
        # The script's own timeout is the whole-process bound; the last
        # argument only guards the harness.
        script = f"echo $$ > {pid}; " + lane_scripts(db, barn_bin, toast, path, path, bound)[lane]
        started = time.monotonic()
        proc = run_streaming(script, bound + KILL_GRACE + 60, kill, startup, probe_timeout)
        # Neither the harness's kill nor the script's own timeout (which
        # needs the whole bound) ended it, so a SIGKILL came from elsewhere.
        proc.outside_kill = (proc.returncode == 137 and not proc.harness_killed
                             and time.monotonic() - started < bound)
        return proc
    return run


class ComparisonDeadline(TimeoutError):
    pass


def run_bounded(lane: str, run, lines: list[str], out: Path, probe_timeout: int = PROBE_SECONDS,
                startup: int = STARTUP_SECONDS, chunk: int = CHUNK, checkpoint: Path | None = None,
                deadline: float | None = None, skip: frozenset[int] | set[int] = frozenset()
                ) -> tuple[list, list[str], list[int]]:
    """Run lines (the preamble, then one probe per line) through one engine in
    bounded processes. Returns its record per line (TIMED_OUT for a probe the
    harness killed, KILLED for one that died of a SIGKILL from elsewhere,
    CRASHED for one Toast panicked on),
    record errors, and the indexes of the timed-out lines.
    Every process's transcript is appended to <lane>_raw.txt.

    skip holds the indexes of probes the other engine did not finish. Its
    restarts left them out, so its later probes never saw their effects. A
    probe can change the database: run 45489928135's F07137 recycled #3 on
    Barn, then Toast panicked on it, so Barn's later probes ran with no
    programmer and raised E_PERM where Toast's did not. Here the chunk's
    process leaves the skipped probes out too, and each one then runs in a
    process of its own after the probes before it, so it still has a record."""
    records: list = [None] * len(lines)
    errors: list[str] = []
    timed_out: list[int] = []
    transcript = out / f"{lane}_raw.txt"
    transcript.write_text("", encoding="utf-8")
    if checkpoint is not None:
        checkpoint.mkdir(parents=True, exist_ok=True)
    for start in range(1, len(lines), chunk):
        ids = range(start, min(start + chunk, len(lines)))
        held = [i for i in ids if i in skip]
        saved = checkpoint / f"{lane}-{start}.json" if checkpoint is not None else None
        state = json.loads(saved.read_bytes()) if saved is not None and saved.is_file() else None
        if state is not None and state.get("skip", []) == held:
            if records[0] is None:
                records[0] = state["preamble"]
            records[ids.start:ids.stop] = state["records"]
            timed_out.extend(i for i in ids if records[i] == TIMED_OUT)
            with transcript.open("a", encoding="utf-8", newline="") as stream:
                stream.write(state["transcript"])
            continue
        offset = transcript.stat().st_size if saved is not None else 0
        errors_before = len(errors)
        stuck: set[int] = set()
        # The chunk without the skipped probes, then each skipped probe after
        # the probes before it.
        passes = [[i for i in ids if i not in skip]] + [[i for i in ids if i < h and i not in skip] + [h]
                                                         for h in held]
        for base in passes:
            while True:
                run_ids = [i for i in base if i not in stuck]
                if all(records[i] is not None for i in run_ids):
                    break
                if deadline is not None and time.monotonic() >= deadline:
                    raise ComparisonDeadline(f"{lane}: cycle deadline before inputs {run_ids[0]}..{run_ids[-1]}")
                bound = startup + probe_timeout * (1 + len(run_ids))
                print(f"==> {lane}: inputs {run_ids[0]}..{run_ids[-1]} bound {bound}s", file=sys.stderr)
                proc = run(lane, [lines[0]] + [lines[i] for i in run_ids], bound)
                span = f"inputs {run_ids[0]}..{run_ids[-1]}"
                with transcript.open("a", encoding="utf-8") as f:
                    f.write(f"--- process: {span} without {sorted(stuck)}, bound {bound}s, exit {proc.returncode} ---\n"
                            f"{proc.stdout}\n--- STDERR ---\n{proc.stderr}\n")
                crashed = (lane == "toast" and proc.returncode == TOAST_PANIC_EXIT
                           and TOAST_PANIC in proc.stdout + proc.stderr)
                killed = crashed or proc.returncode in TIMEOUT_EXITS
                if proc.returncode != 0 and not killed:
                    raise RuntimeError(f"{lane} exited {proc.returncode}; see {transcript}")
                got = results(proc.stdout)
                if not got:
                    raise RuntimeError(f"{lane} printed no preamble result (exit {proc.returncode}); see {transcript}")
                if records[0] is None:
                    records[0] = got[0]
                for i, record in zip(run_ids, got[1:]):
                    if records[i] is None:
                        records[i] = record
                done = len(got) - 1
                if killed and done >= len(run_ids):
                    errors.append(f"{lane}: killed after every result of {span}; see {transcript}")
                    break
                if not killed:
                    if done != len(run_ids):
                        errors.append(f"{lane}: {done} result records for {len(run_ids)} {span}; see {transcript}")
                    break
                # Killed or crashed: the probe after the last record never finished.
                hung = run_ids[done]
                stuck.add(hung)
                if records[hung] is None and crashed:
                    records[hung] = CRASHED
                elif records[hung] is None and getattr(proc, "outside_kill", False):
                    records[hung] = KILLED
                elif records[hung] is None:
                    records[hung] = TIMED_OUT
                    timed_out.append(hung)
                else:
                    errors.append(f"{lane}: input {hung} completed once but timed out on replay; see {transcript}")
        if saved is not None and len(errors) == errors_before:
            with transcript.open("rb") as stream:
                stream.seek(offset)
                raw = stream.read().decode("utf-8")
            staged = saved.with_suffix(".tmp")
            staged.write_text(json.dumps({"preamble": records[0], "records": records[ids.start:ids.stop],
                                          "skip": held, "transcript": raw}), encoding="utf-8")
            staged.replace(saved)
    return records, errors, timed_out


def load_programs(dirs: list[Path], oracle_missing: re.Pattern | None = None
                  ) -> tuple[dict[str, dict[str, str]], dict[str, int], dict[str, dict]]:
    """Unique compared sources -> their first corpus record (origin path,
    lane, and the choice bytes of a structured record), exclusion counts,
    and per-lane counts. Each corpus directory is one lane."""
    records: list[tuple[str, str, str | None]] = []  # lane, path, string source
    choice_paths: list[str] = []
    lanes: dict[str, dict] = {}
    for directory in dirs:
        lane = str(directory)
        lanes[lane] = {"records": 0, "duplicates": 0, "excluded": 0, "eligible": 0, "completed": 0,
                       "undecodable": []}
        if not directory.is_dir():
            print(f"corpus directory missing: {directory}", file=sys.stderr)
            continue
        for path in sorted(directory.iterdir()):
            if not path.is_file():
                continue
            data = path.read_bytes()
            records.append((lane, str(path.resolve()), decode_corpus_file(data)))
            if is_choices_record(data):
                choice_paths.append(records[-1][1])
    rendered = render_choices(choice_paths)

    programs: dict[str, dict[str, str]] = {}
    excluded: dict[str, int] = {}
    seen = set()
    for lane, path, source in records:
        counts = lanes[lane]
        counts["records"] += 1
        record = {"origin": path, "lane": lane}
        if path in rendered:
            # moo-fuzz-source omits empty fields: no choices means zero bytes.
            record["choices"] = rendered[path].get("choices", "")
            source = rendered[path].get("source")
            error = rendered[path].get("error")
        else:
            error = None if source is not None else "not one string or []byte value"
        if source is None:
            reason = "undecodable corpus record"
            counts["undecodable"].append({"path": path, "error": error})
        elif source in seen:
            counts["duplicates"] += 1
            continue
        else:
            seen.add(source)
            reason = exclusion(source, oracle_missing) or (None if len(probe("F00000", source)) <= MAX_LINE
                                           else "longer than one emergency-mode line")
        if reason:
            excluded[reason] = excluded.get(reason, 0) + 1
            counts["excluded"] += 1
        else:
            programs[source] = record
            counts["eligible"] += 1
    return programs, excluded, lanes


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("corpus", type=Path, nargs="+", help="Go fuzz corpus directories")
    # Test_conf.db is byte-identical to the fixture the Toast oracle manifest
    # pins (profiles/toast/stock-wsl-testdb.json database_checksum). Toast
    # segfaults loading the repository's larger Test.db.
    ap.add_argument("--db", type=Path, default=REPO / "Test_conf.db")
    ap.add_argument("--toast", default=TOAST, help="Toast binary (path inside WSL on Windows)")
    ap.add_argument("--barn-linux", type=Path, help="prebuilt linux barn (default: cross-compile now)")
    ap.add_argument("--out", type=Path, default=REPO / ".tmp" / "fuzz_differential")
    ap.add_argument("--probe-timeout", type=int, default=PROBE_SECONDS,
                    help="harness seconds per input; an engine process gets STARTUP_SECONDS plus this per input")
    ap.add_argument("--minutes", type=int, help="Stop starting engine batches after this many minutes")
    ap.add_argument("--checkpoint", type=Path, help="Temporary completed batches for a retry of this comparison")
    args = ap.parse_args()
    deadline = time.monotonic() + 60 * args.minutes if args.minutes is not None else None

    args.out.mkdir(parents=True, exist_ok=True)
    barn_bin = args.barn_linux or (args.out / "barn_linux")
    if not args.barn_linux:
        build_barn_linux(barn_bin)
    oracle_missing = sorted(set(engine_builtins("barn", args.db, barn_bin, args.toast, args.out))
                            - set(engine_builtins("toast", args.db, barn_bin, args.toast, args.out)))
    programs, excluded, corpus_lanes = load_programs(args.corpus, oracle_missing_re(oracle_missing))
    if not programs:
        print("no comparable programs in the corpus", file=sys.stderr)
        return 2

    keyed = [("F%05d" % i, source, record) for i, (source, record) in enumerate(programs.items(), 1)]
    inputs = [(line, ";;" + line) for line in [PREAMBLE] + [probe(k, s) for k, s, _ in keyed]]
    # The nightly job builds its own Toast from the pinned ref, so the report
    # names the exact binary: sha256 and its -v version line. Toast's -v
    # prints to stderr and exits 1 (server.cc main, case 'v').
    ident = run_wsl(f"set -euo pipefail; sha256sum {args.toast} | cut -d' ' -f1; {args.toast} -v 2>&1 || true", 60)
    toast_sha, toast_version = (ident.stdout.splitlines() + ["", ""])[:2]
    if ident.returncode != 0 or not toast_version.startswith("ToastStunt version "):
        print(f"cannot identify toast binary: {ident.stdout.strip()} {ident.stderr.strip()}", file=sys.stderr)
        return 2
    lane_inputs = {"barn": [b for b, _ in inputs], "toast": [t for _, t in inputs]}
    checkpoint = args.checkpoint
    if checkpoint is not None:
        identity = hashlib.sha256(json.dumps([toast_sha, STARTUP_SECONDS, CHUNK, args.probe_timeout,
                                              lane_inputs]).encode())
        for file in (Path(__file__), args.db, barn_bin):
            with file.open("rb") as stream:
                identity.update(hashlib.file_digest(stream, "sha256").digest())
        checkpoint /= identity.hexdigest()
    for lane, lines in lane_inputs.items():
        write_inputs(args.out / f"{lane}_in.txt", lines, lane)
    run = engine_runner(args.db, barn_bin, args.toast, args.out, args.probe_timeout)
    records, record_errors, timeouts, killed, crashed = {}, [], {}, {}, {}
    for lane in ("toast", "barn"):
        try:
            # Barn leaves out the probes Toast did not finish, as Toast's
            # restarts did, so both engines' later probes see one database.
            skip = ({i for i, record in enumerate(records["toast"]) if record in (TIMED_OUT, KILLED, CRASHED)}
                    if lane == "barn" else set())
            records[lane], errors, timed_out = run_bounded(lane, run, lane_inputs[lane], args.out, args.probe_timeout,
                                                          checkpoint=checkpoint, deadline=deadline, skip=skip)
        except ComparisonDeadline as error:
            print(error, file=sys.stderr)
            return 124
        # Without one record per input the positions mean nothing.
        for message in errors:
            print(message, file=sys.stderr)
        record_errors += errors
        timeouts[lane] = [keyed[i - 1][0] for i in timed_out]
        killed[lane] = [keyed[i - 1][0] for i in range(1, len(records[lane])) if records[lane][i] == KILLED]
        crashed[lane] = [keyed[i - 1][0] for i in range(1, len(records[lane])) if records[lane][i] == CRASHED]

    rows = []
    completed = 0
    for index, (key, source, record) in enumerate(keyed if not record_errors else [], 1):
        t_raw, b_raw = records["toast"][index], records["barn"][index]
        t, b = outcome(key, t_raw), outcome(key, b_raw)
        if t is not None and b is not None:
            completed += 1
            corpus_lanes[record["lane"]]["completed"] += 1
        if b_raw.startswith("Error: internal error"):
            # A recovered Go panic is a Barn defect whatever Toast does.
            kind = "divergence"
        elif t_raw in TOAST_UNFINISHED and b_raw in BARN_ABORTED:
            kind = "aborted on both"
        elif t_raw == CRASHED and b is not None:
            # The pinned Toast panicked where Barn has a result: a Toast bug
            # (reported upstream), so nothing to compare. Listed under its own
            # kind; unlike a Toast timeout or outside kill it does not make
            # the run inconclusive.
            kind = "toast crashed"
        elif (t_raw in ABORTED and b is not None) or (b_raw in BARN_ABORTED and t is not None):
            kind = "aborted on " + ("toast" if t is None else "barn")
        elif t is None or b is None:
            kind = "unknown"
        else:
            kind = "match" if t == b else "divergence"
        rows.append({"key": key, "kind": kind, **record, "source": source,
                     "toast": t or t_raw, "barn": b or b_raw,
                     "toast_raw": t_raw, "barn_raw": b_raw,
                     "toast_timed_out": t_raw == TIMED_OUT, "barn_timed_out": b_raw == TIMED_OUT})

    counts: dict[str, int] = {}
    for row in rows:
        counts[row["kind"]] = counts.get(row["kind"], 0) + 1
    # Record-count errors prevent attribution to a source, but cannot erase
    # an explicit recovered Go panic in the preserved Barn transcript.
    recovered_panics = [record for record in records["barn"]
                        if record and record.startswith("Error: internal error")]
    inconclusive = bool(record_errors or not completed or counts.get("unknown")
                        or counts.get("aborted on toast") or counts.get("aborted on barn"))
    status = 1 if counts.get("divergence") or recovered_panics else 2 if inconclusive else 0
    summary = {
        "outcome": {0: "success", 1: "divergence", 2: "inconclusive"}[status],
        "loaded": len(programs) + sum(excluded.values()),
        "eligible": len(programs), "excluded": sum(excluded.values()),
        "completed_pairs": completed,
        "aborted_pairs": sum(counts.get(kind, 0) for kind in
                             ("aborted on both", "aborted on toast", "aborted on barn")),
        "unknown_pairs": counts.get("unknown", 0),
        "toast_crashed_pairs": counts.get("toast crashed", 0),
        "partial": completed != len(programs),
        "counts": counts, "record_errors": record_errors, "recovered_panics": recovered_panics,
        "timeouts": timeouts, "killed": killed, "crashed": crashed, "lanes": corpus_lanes,
        "oracle_missing_builtins": oracle_missing,
    }
    report = [
        "# Barn vs Toast fuzz differential", "",
        f"- outcome: {summary['outcome']}; partial coverage: {summary['partial']}",
        f"- programs loaded: {summary['loaded']}; eligible: {len(programs)}; completed comparisons: {completed}",
        f"- results: {json.dumps(counts, sort_keys=True)}",
        f"- Toast crashed with a Barn result (known Toast bugs, not compared): {summary['toast_crashed_pairs']}",
        f"- record errors: {json.dumps(record_errors)}",
        f"- recovered Barn panics: {json.dumps(recovered_panics)}",
        f"- timed out (harness killed the engine): {json.dumps(timeouts)}",
        f"- killed by a signal the harness did not send (memory limit): {json.dumps(killed)}",
        f"- crashed (the engine panicked and aborted): {json.dumps(crashed)}",
        f"- excluded: {json.dumps(excluded, sort_keys=True)}",
        f"- Barn builtins the Toast oracle lacks: {json.dumps(oracle_missing)}",
        f"- bounds: fg_ticks {FG_TICKS}, fg_seconds {FG_SECONDS}; harness {args.probe_timeout}s per input, "
        f"{CHUNK} inputs per process; db `{args.db}`",
        f"- toast binary: `{args.toast}` sha256 `{toast_sha}` version `{toast_version}`", "",
        "## lanes", "",
    ]
    for lane, lane_counts in corpus_lanes.items():
        shown = {name: value for name, value in lane_counts.items() if name != "undecodable"}
        report.append(f"- `{lane}`: {json.dumps(shown)}; undecodable: {len(lane_counts['undecodable'])}")
    report.append("")
    for lane, keys in timeouts.items():
        if keys:
            report += [f"## timed out on {lane} ({len(keys)})", "",
                       f"No result within the harness bound; partial transcript in `{lane}_raw.txt`.", "",
                       *(f"- {key}" for key in keys), ""]
    for lane, keys in killed.items():
        if keys:
            report += [f"## killed on {lane} ({len(keys)})", "",
                       f"The engine died of a SIGKILL the harness did not send; partial transcript in `{lane}_raw.txt`.",
                       "", *(f"- {key}" for key in keys), ""]
    for lane, keys in crashed.items():
        if keys:
            report += [f"## crashed on {lane} ({len(keys)})", "",
                       f"The engine panicked and aborted on this input; its log is in `{lane}_raw.txt`.",
                       "", *(f"- {key}" for key in keys), ""]
    producers = value_producers(rows)
    text = "\n".join(report + row_sections(rows, producers, public=False))
    (args.out / "report.md").write_text(text, encoding="utf-8")
    (args.out / "results.json").write_text(json.dumps({"summary": summary, "excluded": excluded, "rows": rows,
                                                       "records": records}, indent=2),
                                           encoding="utf-8")
    print("\n".join(report + row_sections(rows, producers, public=True)))
    return status


def row_sections(rows: list[dict], producers: dict[str, str], public: bool) -> list[str]:
    """The report's per-row sections; producers is value_producers(rows).
    public (the printed job log) withholds the program, and the choice bytes
    that render it, of a row Toast crashed on (see WITHHELD_SOURCE); its key,
    class and results stay."""
    lines = []
    for kind in ("divergence", "aborted on barn", "aborted on toast", "toast crashed", "aborted on both", "unknown"):
        listed = [r for r in rows if r["kind"] == kind]
        if listed:
            lines += [f"## {kind} ({len(listed)})", ""]
        for r in listed:
            withheld = public and r["toast_raw"] == CRASHED
            lines += [f"### {r['key']} `{Path(r['origin']).name}`", "", f"- lane: `{r['lane']}`"]
            if "choices" in r and not withheld:
                lines.append(f"- choices (hex): `{r['choices']}`")
            if kind == "divergence":
                # scripts/fuzz_report.py opens one issue per class.
                lines.append(f"- signature: {divergence_class(r['toast'], r['barn'], producers.get(r['key']))}")
            lines += ["", "```moo", WITHHELD_SOURCE if withheld else r["source"], "```", "",
                      f"- toast: `{r['toast']}`", f"- barn: `{r['barn']}`", ""]
    return lines


if __name__ == "__main__":
    sys.exit(main())
