import contextlib
import hashlib
import io
import json
import re
import shutil
import subprocess
import tempfile
import time
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

import bench_differ
import fuzz_report
from bench_differ import REPO
from fuzz_differential import (CRASHED, KILLED, TIMED_OUT, ComparisonDeadline, decode_corpus_file, divergence_class,
                               engine_runner, exclusion, load_programs, main, oracle_missing_re, outcome, probe,
                               render_choices, results, run_bounded, value_producers)

# Real records copied byte for byte from Go's fuzz cache of the structured
# targets, as Go's internal/fuzz marshalCorpusFile wrote them.
FIXTURES = Path(__file__).resolve().parent / "fixtures" / "fuzz"
VM_RECORD = FIXTURES / "FuzzStructuredSourceExecution" / "e58adbf989baa13f"
COMPILER_RECORD = FIXTURES / "FuzzStructuredCompileVerifiable" / "0c4d4bbfffc14e70"


def go_owner_source(choices: bytes, generator: str = "structured-ascii") -> str:
    """The program cmd/moo-fuzz-source prints for raw choice bytes on stdin."""
    return subprocess.run(["go", "run", "./cmd/moo-fuzz-source", "--generator", generator], cwd=REPO,
                          input=choices, capture_output=True, check=True).stdout.decode("utf-8").removesuffix("\n")

# Excerpts of real lane output from the first local run (2026-11-06).
TOAST_STDOUT = """
LambdaMOO Emergency Holographic Wizard Mode
-------------------------------------------
"Please state the nature of the wizardly emergency..."
(Type `help' for assistance.)

** Now running emergency commands as #3 ...

=> 0
=> {"F00001", "value", {0, {"Line 1:  syntax error"}}}
#3 <- VERB:
=> {"F00002", "raised", E_VARNF}
=> *Aborted*
Bye.  (saving database)

"""

BARN_STDOUT = """=> 0
=> {"F00001", "value", {1, {0}}}
=> {"F00002", "value", {1, "a
b"}}
Error: internal error: boom
-- skipped
"""


HANG = object()
# A probe Toast panics on: the process prints Toast's real panic line
# (toast_raw.txt of run 48941805156) and exits 134 after the records before it.
CRASH = object()
TOAST_PANIC_LINE = "Dec 12 14:09:55: *** PANIC: Missing END_CATCH in DECOMPILE!\n"
# Barn's record for a probe it aborted on ticks or seconds: its only top-level
# error line in barn_raw.txt of run 48941805156 (4834 of them, never
# "=> *Aborted*").
BARN_ABORT = "Error: E_MAXREC"


class FakeEngine:
    """Stands in for engine_runner's run(lane, lines, bound). outputs[lane][n]
    is the record the engine prints for input n (0 is the preamble, n is
    probe Fnnnnn). On HANG it stops printing and returns as coreutils
    timeout does after killing the engine (exit 124); the records printed
    before that are kept, as both engines flush them."""

    def __init__(self, outputs):
        self.outputs = outputs
        self.calls = []

    def __call__(self, lane, lines, bound):
        self.calls.append((lane, list(lines), bound))
        printed = []
        for line in lines:
            m = re.search(r'"F(\d{5})"', line)
            record = self.outputs[lane][int(m.group(1)) if m else 0]
            if record is HANG:
                return SimpleNamespace(returncode=124, stdout="\n".join(printed) + "\n", stderr="")
            if record is CRASH:
                return SimpleNamespace(returncode=134, stdout="\n".join(printed) + "\n", stderr=TOAST_PANIC_LINE)
            printed.append(record)
        return SimpleNamespace(returncode=0, stdout="\n".join(printed) + "\n", stderr="")


class RawEngine(FakeEngine):
    """Prints a lane's whole transcript verbatim, whatever its record count,
    unless it holds a HANG or the process runs only some of the probes."""

    def __init__(self, outputs, probes=None):
        super().__init__(outputs)
        self.probes = probes

    def __call__(self, lane, lines, bound):
        if HANG in self.outputs[lane] or CRASH in self.outputs[lane] or (self.probes is not None and len(lines) - 1 != self.probes):
            return super().__call__(lane, lines, bound)
        self.calls.append((lane, list(lines), bound))
        return SimpleNamespace(returncode=0, stdout="\n".join(self.outputs[lane]) + "\n", stderr="")


def value(key, v=1):
    return f'=> {{"{key}", "value", {{1, {v}}}}}'


class BoundedRunTests(unittest.TestCase):
    def lines(self, n):
        return [";;preamble"] + [";;" + probe("F%05d" % i, f"return {i};") for i in range(1, n + 1)]

    def test_hanging_probe_times_out_and_later_probes_still_run(self):
        outputs = {"toast": ["=> 0", value("F00001"), HANG, value("F00003"), value("F00004")]}
        engine = FakeEngine(outputs)
        with tempfile.TemporaryDirectory() as directory:
            records, errors, timed_out = run_bounded("toast", engine, self.lines(4), Path(directory),
                                                     probe_timeout=10, startup=30, chunk=20)
            transcript = Path(directory, "toast_raw.txt").read_text(encoding="utf-8")
        self.assertEqual(records, ["=> 0", value("F00001"), TIMED_OUT, value("F00003"), value("F00004")])
        self.assertEqual((errors, timed_out), ([], [2]))
        # The partial transcript of the killed process is kept as evidence.
        self.assertIn(value("F00001"), transcript)
        self.assertIn("exit 124", transcript)
        first, second = engine.calls
        # Each process is bounded by its own inputs, not by Toast's limits.
        self.assertEqual(first[2], 30 + 10 * 5)
        # The restart replays the probes before the stuck one, so later
        # probes see the same database state as in one process, and skips it.
        self.assertEqual(second[1], [self.lines(4)[i] for i in (0, 1, 3, 4)])
        self.assertEqual(second[2], 30 + 10 * 4)

    def test_chunks_bound_processes_and_each_starts_with_the_preamble(self):
        outputs = {"barn": ["=> 0"] + [value("F%05d" % i) for i in range(1, 6)]}
        engine = FakeEngine(outputs)
        with tempfile.TemporaryDirectory() as directory:
            records, errors, timed_out = run_bounded("barn", engine, self.lines(5), Path(directory),
                                                     probe_timeout=10, startup=30, chunk=2)
        self.assertEqual(records, outputs["barn"])
        self.assertEqual((errors, timed_out), ([], []))
        self.assertEqual([len(lines) for _, lines, _ in engine.calls], [3, 3, 2])
        self.assertTrue(all(lines[0] == ";;preamble" for _, lines, _ in engine.calls))

    def test_retry_restores_only_completed_batches_and_preserves_their_transcript(self):
        outputs = {"barn": ["=> 0"] + [value("F%05d" % i) for i in range(1, 5)]}
        engine = FakeEngine(outputs)
        with tempfile.TemporaryDirectory() as directory:
            out = Path(directory)
            checkpoint = out / "progress"
            with patch("fuzz_differential.time.monotonic", side_effect=[2, 11]):
                with self.assertRaises(ComparisonDeadline):
                    run_bounded("barn", engine, self.lines(4), out, chunk=2, checkpoint=checkpoint, deadline=10)
            engine.calls.clear()
            records, errors, timed_out = run_bounded(
                "barn", engine, self.lines(4), out, chunk=2, checkpoint=checkpoint)
            transcript = (out / "barn_raw.txt").read_text(encoding="utf-8")

        self.assertEqual((records, errors, timed_out), (outputs["barn"], [], []))
        self.assertEqual([lines for _, lines, _ in engine.calls], [[self.lines(4)[i] for i in (0, 3, 4)]])
        self.assertIn("process: inputs 1..2", transcript)
        self.assertIn("process: inputs 3..4", transcript)

    def test_two_hanging_probes_in_one_chunk(self):
        outputs = {"toast": ["=> 0", HANG, value("F00002"), HANG]}
        with tempfile.TemporaryDirectory() as directory:
            records, errors, timed_out = run_bounded("toast", FakeEngine(outputs), self.lines(3), Path(directory),
                                                     probe_timeout=1, startup=1, chunk=20)
        self.assertEqual(records, ["=> 0", TIMED_OUT, value("F00002"), TIMED_OUT])
        self.assertEqual((errors, timed_out), ([], [1, 3]))

    def test_probe_killed_outside_the_harness_is_not_a_timeout(self):
        # engine_runner marks exit 137 with no harness kill, before the bound.
        def engine(lane, lines, bound):
            if any("F00002" in line for line in lines):
                return SimpleNamespace(returncode=137, stdout=f"=> 0\n{value('F00001')}\n", stderr="",
                                       outside_kill=True)
            return FakeEngine({"barn": ["=> 0", value("F00001"), None, value("F00003")]})(lane, lines, bound)
        with tempfile.TemporaryDirectory() as directory:
            records, errors, timed_out = run_bounded("barn", engine, self.lines(3), Path(directory),
                                                     probe_timeout=1, startup=1, chunk=20)
        self.assertEqual(records, ["=> 0", value("F00001"), KILLED, value("F00003")])
        self.assertEqual((errors, timed_out), ([], []))

    def test_toast_panic_is_recorded_on_its_probe_and_later_probes_still_run(self):
        # Run 43806699303: Toast caught signal 11 on F02683 and aborted (exit 134).
        def engine(lane, lines, bound):
            if any("F00002" in line for line in lines):
                return SimpleNamespace(returncode=134, stdout=f"=> 0\n{value('F00001')}\n",
                                       stderr="Nov 16 06:54:38: *** PANIC: Caught signal 11\n")
            return FakeEngine({"toast": ["=> 0", value("F00001"), None, value("F00003")]})(lane, lines, bound)
        with tempfile.TemporaryDirectory() as directory:
            records, errors, timed_out = run_bounded("toast", engine, self.lines(3), Path(directory),
                                                     probe_timeout=1, startup=1, chunk=20)
            transcript = Path(directory, "toast_raw.txt").read_text(encoding="utf-8")
        self.assertEqual(records, ["=> 0", value("F00001"), CRASHED, value("F00003")])
        self.assertEqual((errors, timed_out), ([], []))
        self.assertIn("PANIC: Caught signal 11", transcript)

    def test_barn_leaves_out_probes_toast_did_not_finish(self):
        # Run 45489928135 (#1148): Toast panicked on F07137, which recycles
        # #3 on Barn; Toast's restart left it out, Barn's process did not, and
        # Barn's F07140 then raised E_PERM where Toast raised E_TYPE.
        def engine(lane, lines, bound):
            calls.append([re.search(r'"F(\d{5})"', line).group(1) if '"F' in line else "pre" for line in lines])
            if lane == "toast" and any("F00002" in line for line in lines):
                return SimpleNamespace(returncode=134, stdout=f"=> 0\n{value('F00001')}\n",
                                       stderr="*** PANIC: Missing END_CATCH in DECOMPILE!\n")
            printed, recycled = ["=> 0"], False
            for line in lines[1:]:
                key = re.search(r'"(F\d{5})"', line).group(1)
                recycled |= key == "F00002"
                printed.append('=> {"F00003", "raised", E_PERM}' if key == "F00003" and recycled
                               else "Error: E_MAXREC" if key == "F00002" else value(key))
            return SimpleNamespace(returncode=0, stdout="\n".join(printed) + "\n", stderr="")
        calls = []
        with tempfile.TemporaryDirectory() as directory:
            out = Path(directory)
            toast, _, _ = run_bounded("toast", engine, self.lines(3), out, probe_timeout=1, startup=1, chunk=20)
            skip = {i for i, record in enumerate(toast) if record == CRASHED}
            calls.clear()
            barn, errors, timed_out = run_bounded("barn", engine, self.lines(3), out, probe_timeout=1, startup=1,
                                                  chunk=20, skip=skip)
        self.assertEqual(skip, {2})
        self.assertEqual(barn, ["=> 0", value("F00001"), "Error: E_MAXREC", value("F00003")])
        self.assertEqual((errors, timed_out), ([], []))
        # The chunk without F00002, then F00002 after the probes before it.
        self.assertEqual(calls, [["pre", "00001", "00003"], ["pre", "00001", "00002"]])

    def test_barn_exit_134_and_toast_exit_134_without_a_panic_still_raise(self):
        panic = "*** PANIC: Caught signal 11\n"
        for lane, stderr in (("barn", panic), ("toast", "")):
            engine = lambda lane, lines, bound: SimpleNamespace(  # noqa: E731
                returncode=134, stdout="=> 0\n", stderr=stderr)
            with tempfile.TemporaryDirectory() as directory:
                with self.assertRaisesRegex(RuntimeError, f"{lane}.*134"):
                    run_bounded(lane, engine, self.lines(1), Path(directory), probe_timeout=1, startup=1, chunk=20)

    def test_record_count_mismatch_is_an_error(self):
        engine = lambda lane, lines, bound: SimpleNamespace(returncode=0, stdout="=> 0\n", stderr="")  # noqa: E731
        with tempfile.TemporaryDirectory() as directory:
            _, errors, _ = run_bounded("barn", engine, self.lines(1), Path(directory),
                                       probe_timeout=1, startup=1, chunk=20)
        self.assertEqual(len(errors), 1)

    def test_other_engine_failure_still_raises_with_raw_output_kept(self):
        engine = lambda lane, lines, bound: SimpleNamespace(returncode=7, stdout="raw", stderr="err")  # noqa: E731
        with tempfile.TemporaryDirectory() as directory:
            with self.assertRaisesRegex(RuntimeError, "toast.*7"):
                run_bounded("toast", engine, self.lines(1), Path(directory), probe_timeout=1, startup=1, chunk=20)
            self.assertIn("raw", Path(directory, "toast_raw.txt").read_text(encoding="utf-8"))

    def fake_toast(self, out):
        """A stand-in Toast that, like the pinned Toast in an empty named
        while loop, never returns from a HANG input and ignores SIGTERM."""
        fake = out / "fake_toast.sh"
        fake.write_text("trap '' TERM\n"
                        "while IFS= read -r line; do\n"
                        "  case \"$line\" in\n"
                        "    quit) echo 'Bye.'; exit 0 ;;\n"
                        "    *HANG*) while :; do sleep 1; done ;;\n"
                        "    *OOM*) kill -KILL $$ ;;\n"
                        "    *CRASH*) echo '*** PANIC: Caught signal 11' >&2; trap - ABRT; kill -ABRT $$ ;;\n"
                        "    *) echo \"=> $line\" ;;\n"
                        "  esac\n"
                        "done\n", encoding="utf-8", newline="\n")
        db = out / "in.db"
        db.write_text("db", encoding="utf-8")
        return db, "bash " + bench_differ.to_wsl(fake)

    def test_real_shell_kills_an_engine_that_ignores_sigterm(self):
        # The lane's coreutils timeout must kill it and keep what it printed before.
        with tempfile.TemporaryDirectory() as directory:
            out = Path(directory)
            db, toast = self.fake_toast(out)
            lines = [";;preamble", ";;one", ";;HANG", ";;three"]
            run = engine_runner(db, out / "barn", toast, out, probe_timeout=60, startup=60)
            records, errors, timed_out = run_bounded("toast", run, lines, out, probe_timeout=1, startup=1,
                                                     chunk=20)
        self.assertEqual(records, ["=> ;;preamble", "=> ;;one", TIMED_OUT, "=> ;;three"])
        self.assertEqual((errors, timed_out), ([], [2]))

    def test_real_shell_engine_killed_by_another_sender_is_killed_not_timed_out(self):
        # As the OOM killer does: the engine dies of SIGKILL well within its bound.
        with tempfile.TemporaryDirectory() as directory:
            out = Path(directory)
            db, toast = self.fake_toast(out)
            lines = [";;preamble", ";;one", ";;OOM", ";;three"]
            run = engine_runner(db, out / "barn", toast, out, probe_timeout=60, startup=60)
            records, errors, timed_out = run_bounded("toast", run, lines, out, probe_timeout=60, startup=60,
                                                     chunk=20)
            transcript = Path(directory, "toast_raw.txt").read_text(encoding="utf-8")
        self.assertEqual(records, ["=> ;;preamble", "=> ;;one", KILLED, "=> ;;three"])
        self.assertEqual((errors, timed_out), ([], []))
        self.assertIn("exit 137", transcript)

    def test_real_shell_engine_that_panics_is_crashed_and_the_rest_run(self):
        with tempfile.TemporaryDirectory() as directory:
            out = Path(directory)
            db, toast = self.fake_toast(out)
            lines = [";;preamble", ";;one", ";;CRASH", ";;three"]
            run = engine_runner(db, out / "barn", toast, out, probe_timeout=60, startup=60)
            records, errors, timed_out = run_bounded("toast", run, lines, out, probe_timeout=60, startup=60,
                                                     chunk=20)
            transcript = Path(directory, "toast_raw.txt").read_text(encoding="utf-8")
        self.assertEqual(records, ["=> ;;preamble", "=> ;;one", CRASHED, "=> ;;three"])
        self.assertEqual((errors, timed_out), ([], []))
        self.assertIn("exit 134", transcript)

    def test_real_shell_kills_a_stalled_engine_after_probe_timeout(self):
        # The whole-process bound is 30 + 1 * 4 seconds; the hung probe must
        # end about probe_timeout after the record before it, with the engine
        # (the fake's bash, in timeout's process group) killed, not orphaned.
        with tempfile.TemporaryDirectory() as directory:
            out = Path(directory)
            db, toast = self.fake_toast(out)
            lines = [";;preamble", ";;one", ";;HANG", ";;three"]
            run = engine_runner(db, out / "barn", toast, out, probe_timeout=1, startup=30)
            started = time.monotonic()
            records, errors, timed_out = run_bounded("toast", run, lines, out, probe_timeout=1, startup=30,
                                                     chunk=20)
            elapsed = time.monotonic() - started
            transcript = Path(directory, "toast_raw.txt").read_text(encoding="utf-8")
            # "[f]ake" keeps the pattern from matching the probe's own command line.
            left = bench_differ.run_wsl(f"pgrep -f '{bench_differ.to_wsl(out)}/[f]ake_toast.sh'", 60)
        self.assertEqual(records, ["=> ;;preamble", "=> ;;one", TIMED_OUT, "=> ;;three"])
        self.assertEqual((errors, timed_out), ([], [2]))
        self.assertIn("bound 34s, exit 137", transcript)
        self.assertLess(elapsed, 15)
        self.assertEqual((left.returncode, left.stdout), (1, ""))


class CorpusFileTests(unittest.TestCase):
    def test_go_quoted_string(self):
        data = b'go test fuzz v1\nstring("return \\"a\\\\b\\";\\n\\treturn 1;")\n'
        self.assertEqual(decode_corpus_file(data), 'return "a\\b";\n\treturn 1;')

    def test_non_ascii_escape_is_decoded_then_excluded(self):
        source = decode_corpus_file(b'go test fuzz v1\nstring("A0000000\\xd0()")\n')
        self.assertEqual(exclusion(source), "non-ASCII or control character")

    def test_other_files_are_not_programs(self):
        self.assertIsNone(decode_corpus_file(b"go test fuzz v1\n[]byte(\"x\")\n"))
        self.assertIsNone(decode_corpus_file(b"not a corpus file\n"))


class StructuredCorpusTests(unittest.TestCase):
    def test_real_record_renders_as_the_go_owner_renders_its_choices(self):
        rendered = render_choices([str(COMPILER_RECORD), str(VM_RECORD)])
        compiler = rendered[str(COMPILER_RECORD)]
        # []byte("#_\"x\xa2"): '#', '_', '"', 'x', 0xa2.
        self.assertEqual(compiler["choices"], "235f2278a2")
        self.assertNotIn("error", compiler)
        for record in rendered.values():
            self.assertEqual(record["source"], go_owner_source(bytes.fromhex(record["choices"])))
        # Go's %q leaves printable UTF-8 runs raw among \x escapes.
        self.assertIn("de9a", rendered[str(VM_RECORD)]["choices"])

    def test_structured_records_are_compared_in_their_ascii_spelling(self):
        # Choice bytes whose program has a string piece "é" (structured.go
        # stringPieces): the Go lanes run it; the differential compares the
        # same program with "e", since it excludes non-ASCII source.
        choices = bytes([0, 0, 1, 5])
        self.assertIn("é", go_owner_source(choices, "structured"))
        with tempfile.TemporaryDirectory() as directory:
            record = Path(directory, "record")
            record.write_bytes(b'go test fuzz v1\n[]byte("\\x00\\x00\\x01\\x05")\n')
            source = render_choices([str(record)])[str(record)]["source"]
        self.assertEqual(source, go_owner_source(choices, "structured").replace("é", "e"))
        self.assertIsNone(exclusion(source))

    def test_lanes_keep_choices_and_count_undecodable_records(self):
        with tempfile.TemporaryDirectory() as directory:
            structured, strings = Path(directory, "structured"), Path(directory, "strings")
            structured.mkdir()
            strings.mkdir()
            shutil.copy(COMPILER_RECORD, structured)
            shutil.copy(VM_RECORD, structured)
            Path(structured, "bad-escape").write_bytes(b'go test fuzz v1\n[]byte("\\q")\n')
            Path(structured, "two-values").write_bytes(b'go test fuzz v1\n[]byte("a")\n[]byte("b")\n')
            Path(strings, "program").write_bytes(b'go test fuzz v1\nstring("return 1;")\n')
            with contextlib.redirect_stderr(io.StringIO()):
                programs, excluded, lanes = load_programs([structured, strings])
        compiled = programs[go_owner_source(bytes.fromhex("235f2278a2"))]
        self.assertEqual(compiled["choices"], "235f2278a2")
        self.assertEqual(compiled["lane"], str(structured))
        self.assertTrue(compiled["origin"].endswith("0c4d4bbfffc14e70"))
        self.assertNotIn("choices", programs["return 1;"])
        # The vm record's program forks, which is never compared.
        self.assertEqual(excluded, {"undecodable corpus record": 2, "fork": 1})
        self.assertEqual({k: v for k, v in lanes[str(structured)].items() if k != "undecodable"},
                         {"records": 4, "duplicates": 0, "excluded": 3, "eligible": 1, "completed": 0})
        self.assertEqual(sorted(Path(u["path"]).name for u in lanes[str(structured)]["undecodable"]),
                         ["bad-escape", "two-values"])
        self.assertEqual(lanes[str(strings)]["eligible"], 1)

    def test_undecodable_record_is_never_a_completed_comparison(self):
        with tempfile.TemporaryDirectory() as directory:
            lane, out = Path(directory, "lane"), Path(directory, "out")
            lane.mkdir()
            shutil.copy(COMPILER_RECORD, lane)
            Path(lane, "bad-escape").write_bytes(b'go test fuzz v1\n[]byte("\\q")\n')
            completed = '=> {"F00001", "value", {1, 0}}'
            engine = FakeEngine({lane: ["=> 0", completed] for lane in ("toast", "barn")})
            with (patch("sys.argv", ["fuzz_differential.py", str(lane), "--barn-linux", "barn", "--out", str(out)]),
                  patch("fuzz_differential.run_wsl", return_value=SimpleNamespace(
                      stdout="fixture-checksum\nToastStunt version fixture\n", stderr="", returncode=0)),
                  patch("fuzz_differential.engine_runner", return_value=engine),
                  patch("fuzz_differential.engine_builtins", return_value=["abs"]),
                  contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(io.StringIO())):
                code = main()
            data = json.loads((out / "results.json").read_text(encoding="utf-8"))
        self.assertEqual(code, 0)
        # The preamble and the one decodable program; nothing for the bad record.
        self.assertEqual([len(lines) for _, lines, _ in engine.calls], [2, 2])
        summary = data["summary"]
        self.assertEqual((summary["loaded"], summary["eligible"], summary["completed_pairs"]), (2, 1, 1))
        self.assertEqual(data["excluded"], {"undecodable corpus record": 1})
        self.assertEqual(summary["lanes"][str(lane)]["completed"], 1)
        self.assertEqual(len(summary["lanes"][str(lane)]["undecodable"]), 1)
        self.assertEqual(data["rows"][0]["choices"], "235f2278a2")
        self.assertEqual(data["rows"][0]["source"], go_owner_source(bytes.fromhex("235f2278a2")))


class ExclusionTests(unittest.TestCase):
    def test_nondeterministic_calls_and_words(self):
        self.assertEqual(exclusion("return ticks_left();"), "ticks_left(): tick budget")
        self.assertEqual(exclusion("fork (0) endfork"), "fork")
        self.assertEqual(exclusion("$server_options.fg_ticks = 1;"), "server_options")

    def test_engine_cache_statistics(self):
        # As in #2129, a consumer can branch or fail based on the observed stats.
        source = ('encode_binary("", `verb_cache_stats() ! ANY => ("$1 1" != l) >> 3.25 >> #-2 >> '
                  '((9223372036854775808 <= 1 ? #0[E_INVARG..E_VARNF] | {l, @o, @2, @2147483648}) '
                  ">= tofloat(n))', n, n);")
        self.assertEqual(exclusion(source), "verb_cache_stats(): engine cache")
        self.assertEqual(exclusion("return pcre_cache_stats();"), "pcre_cache_stats(): engine cache")

    def test_engine_cache_observers_do_not_exclude_ordinary_operations(self):
        self.assertEqual(exclusion("return encode_binary(verb_cache_stats());"),
                         "verb_cache_stats(): engine cache")
        self.assertIsNone(exclusion("return encode_binary(65);"))
        self.assertIsNone(exclusion('return pcre_match("abc", "b");'))
        self.assertIsNone(exclusion('return function_info("abs");'))

    def test_random_salt_crypt(self):
        # #1144: crypt("ee1") hashed with a random salt on both engines.
        self.assertEqual(exclusion('return crypt("ee1");'), "crypt(): random salt")
        self.assertEqual(exclusion('return crypt(s, "a");'), "crypt(): random salt")
        self.assertEqual(exclusion('return crypt(@l);'), "crypt(): random salt")
        self.assertEqual(exclusion('x = [n = 255 -> crypt(), 1 -> 2];'), "crypt(): random salt")
        self.assertEqual(exclusion("return crypt(`l[1] ! E_RANGE, E_TYPE => \"a,b\"');"),
                         "crypt(): random salt")
        self.assertIsNone(exclusion("return crypt(`l[1] ! E_RANGE, E_TYPE => \"a,b\"', {1, 2}[1]);"))
        self.assertIsNone(exclusion('return crypt("ee1", "ab");'))
        self.assertIsNone(exclusion('return crypt(tostr(1, 2), s);'))
        self.assertIsNone(exclusion('return crypt("a)", "$1$x");'))
        self.assertIsNone(exclusion('return #0:crypt("ee1");'))

    def test_builtin_catalog(self):
        # #2205: the zero-argument catalog lists Barn's extra builtins; one
        # named builtin's descriptor is still compared.
        self.assertEqual(exclusion("return function_info();"), "function_info(): builtin catalog")
        self.assertEqual(exclusion("x = function_info( ), sqllog;"), "function_info(): builtin catalog")
        self.assertIsNone(exclusion('return function_info("abs");'))
        self.assertIsNone(exclusion("return #0:function_info();"))

    def test_plain_program_and_lookalike_names(self):
        self.assertIsNone(exclusion("x = {0..0}; return x[1];"))
        self.assertIsNone(exclusion("return times;"))

    def test_builtins_the_oracle_lacks(self):
        # Real divergence of run 45396507340: stock Toast answered `compile 0`.
        missing = oracle_missing_re(["parse_ast", "spellcheck", "validate_ast"])
        self.assertEqual(exclusion("while (validate_ast(@m, abs(0.0).(n), @n))\nendwhile", missing),
                         "validate_ast(): not a builtin of the Toast oracle")
        self.assertEqual(exclusion('x = spellcheck ("a");', missing), "spellcheck(): not a builtin of the Toast oracle")
        # A verb or property of that name, or a longer name, is not the builtin.
        self.assertIsNone(exclusion("return #0:validate_ast(1);", missing))
        self.assertIsNone(exclusion("return reparse_ast(1);", missing))
        self.assertIsNone(exclusion("return $validate_ast(1);", missing))
        self.assertIsNone(oracle_missing_re([]))

    def test_deferred_comparison_is_counted_and_other_sources_remain(self):
        fingerprint = hashlib.sha256(b"return 1;").hexdigest()
        with tempfile.TemporaryDirectory() as directory:
            lane = Path(directory)
            Path(lane, "deferred").write_bytes(b'go test fuzz v1\nstring("return 1;")\n')
            Path(lane, "ordinary").write_bytes(b'go test fuzz v1\nstring("return 2;")\n')
            with patch("fuzz_differential.DEFERRED_COMPARISONS", {fingerprint}):
                programs, excluded, lanes = load_programs([lane])
        self.assertEqual(list(programs), ["return 2;"])
        self.assertEqual(excluded, {"deferred comparison": 1})
        self.assertEqual(lanes[str(lane)]["excluded"], 1)
        self.assertEqual(lanes[str(lane)]["eligible"], 1)


class ResultTests(unittest.TestCase):
    def test_toast_records_skip_banner_notify_and_bye(self):
        self.assertEqual(results(TOAST_STDOUT), [
            "=> 0",
            '=> {"F00001", "value", {0, {"Line 1:  syntax error"}}}',
            '=> {"F00002", "raised", E_VARNF}',
            "=> *Aborted*",
        ])

    def test_toast_wizard_banner_after_a_recycled_wizard_is_not_part_of_a_record(self):
        # Run 50583178031: F03148 recycled #3, the emergency-mode wizard, and
        # Toast printed this before its next prompt (server.cc emergency_mode).
        stdout = ('=> {"F03148", "value", 0}\n'
                  "** Object #3 is not a wizard...\n"
                  "** No objects in database; created #0.\n"
                  "** No wizards in database; wizzed #0.\n"
                  "** Now running emergency commands as #0 ...\n"
                  "\n"
                  '=> {"F03149", "raised", E_PERM, "Permission denied", 0}\n')
        got = results(stdout)
        self.assertEqual(got, ['=> {"F03148", "value", 0}',
                               '=> {"F03149", "raised", E_PERM, "Permission denied", 0}'])
        self.assertEqual(outcome("F03148", got[0]), "value 0")

    def test_barn_record_spans_a_printed_newline(self):
        got = results(BARN_STDOUT)
        self.assertEqual(len(got), 4)
        self.assertEqual(outcome("F00002", got[2]), 'value {1, "a\nb"}')
        self.assertEqual(got[3], "Error: internal error: boom")

    def test_outcome_checks_the_key(self):
        record = '=> {"F00001", "value", {1, {0}}}'
        self.assertEqual(outcome("F00001", record), "value {1, {0}}")
        self.assertIsNone(outcome("F00002", record))
        self.assertIsNone(outcome("F00001", "=> *Aborted*"))

    def test_probe_passes_each_line_to_eval(self):
        self.assertEqual(
            probe("F00007", 'return "a\nb";'),
            'try r = eval("set_thread_mode(0);", "return \\"a", "b\\";"); return {"F00007", r[1] ? "value" | "compile", '
            'r[1] ? r[2] | 0}; except e (ANY) return {"F00007", "raised", e[1], e[2], e[3]}; endtry')

    def test_probe_keeps_code_comparison_for_host_diagnostics(self):
        self.assertIn(
            'except e (ANY) return {"F00007", "raised", e[1]};',
            probe("F00007", 'return open_network_connection("localhost", 4);'),
        )


class DivergenceClassTests(unittest.TestCase):
    def test_value_class_names_its_producer(self):
        self.assertEqual(divergence_class("value {1}", "value {2}", "function_info()"),
                         "toast value / barn value from function_info()")

    def test_other_classes_are_unchanged(self):
        self.assertEqual(divergence_class("raised E_RANGE, \"x\", 0", "value 1"), "toast raised E_RANGE / barn value")
        self.assertEqual(divergence_class("compile 0", "raised E_TYPE"), "toast compile / barn raised E_TYPE")

    def test_value_producers_asks_the_go_owner_for_value_pairs_only(self):
        # Run 48941805156: F02897 returned function_info(), F05098 callers().
        rows = [
            {"key": "F00001", "kind": "divergence", "source": "return function_info();",
             "toast": 'value {{"run_gc", 0, 0, {}}}', "barn": 'value {{"abs", 1, 1, {-2}}}'},
            {"key": "F00002", "kind": "divergence", "source": "return length(l);",
             "toast": "raised E_TYPE, \"x\", 0", "barn": "value 1"},
            {"key": "F00003", "kind": "match", "source": "return 1;", "toast": "value 1", "barn": "value 1"},
            {"key": "F00004", "kind": "divergence", "source": "return callers();",
             "toast": 'value {{#-1, "eval", #-1, #-1, #3}}', "barn": 'value {}'},
        ]
        self.assertEqual(value_producers(rows), {"F00001": "function_info()", "F00004": "callers()"})
        self.assertEqual(value_producers(rows[1:3]), {})


class CampaignTests(unittest.TestCase):
    def run_campaign(self, toast, barn, excluded=None, sources=None, choices=None):
        # These are lane transcripts, including the production preamble result.
        # self.log is what main() printed: the public Actions job log.
        sources = sources or [f"return {i};" for i in range(len(toast))]
        programs = {source: {"origin": f"corpus/{i}", "lane": "corpus",
                             **({"choices": choices[i]} if choices and i in choices else {})}
                    for i, source in enumerate(sources)}
        lanes_counts = {"corpus": {"records": len(toast), "duplicates": 0, "excluded": 0,
                                   "eligible": len(toast), "completed": 0, "undecodable": []}}
        engine = RawEngine({"toast": ["=> 0"] + toast, "barn": ["=> 0"] + barn}, len(toast))
        with tempfile.TemporaryDirectory() as directory:
            output = Path(directory)
            with (patch("sys.argv", ["fuzz_differential.py", "corpus", "--barn-linux", "barn",
                                     "--out", directory]),
                  patch("fuzz_differential.load_programs", return_value=(programs, excluded or {}, lanes_counts)),
                  patch("fuzz_differential.run_wsl", return_value=SimpleNamespace(
                      stdout="fixture-checksum\nToastStunt version fixture\n", stderr="", returncode=0)),
                  patch("fuzz_differential.engine_runner", return_value=engine),
                  patch("fuzz_differential.engine_builtins", return_value=["abs"]),
                  contextlib.redirect_stdout(io.StringIO()) as log, contextlib.redirect_stderr(io.StringIO())):
                code = main()
            self.log = log.getvalue()
            return code, json.loads((output / "results.json").read_text()), (output / "report.md").read_text()

    def test_real_abort_output_cannot_pass_without_completed_comparisons(self):
        aborted = results(TOAST_STDOUT)[-1]
        code, data, report = self.run_campaign([aborted], [aborted])
        self.assertEqual(code, 2)
        self.assertEqual(data["summary"]["completed_pairs"], 0)
        self.assertEqual(data["summary"]["aborted_pairs"], 1)
        self.assertEqual(data["summary"]["outcome"], "inconclusive")
        self.assertEqual(data["rows"][0]["toast_raw"], aborted)
        self.assertIn("completed comparisons: 0", report)

    def test_each_divergence_class_is_its_own_finding(self):
        # Run 45396507340 filed 722 divergences as one finding (#1124); each
        # (Toast result, Barn result) class now gets its own.
        toast = ['=> {"F00001", "raised", E_RANGE}', '=> {"F00002", "raised", E_RANGE}', '=> {"F00003", "value", 1}']
        barn = ['=> {"F00001", "raised", E_TYPE}', '=> {"F00002", "raised", E_TYPE}', '=> {"F00003", "value", 2}']
        code, _, text = self.run_campaign(toast, barn)
        self.assertEqual(code, 1)
        self.assertEqual(text.count("- signature: toast raised E_RANGE / barn raised E_TYPE"), 2)
        # `return 2;` cannot give Toast's 1: no return accounts for both values.
        self.assertEqual(text.count("- signature: toast value / barn value from unattributed"), 1)
        findings = fuzz_report.report(text, "./scripts", "ToastDifferential", "commit")
        self.assertEqual([f["input_text"] for f in findings], ["return 0;", "return 2;"])
        self.assertEqual(len({f["signature"] for f in findings}), 2)
        self.assertTrue(all(f["kind"] == "divergence" for f in findings))
        self.assertIn("- toast: `raised E_RANGE`\n- barn: `raised E_TYPE`", findings[0]["first_error"])
        # The same class keeps its signature whatever program shows it first.
        swapped = fuzz_report.report(text.replace("return 0;", "return 9;"), "./scripts", "ToastDifferential", "c")
        self.assertEqual(swapped[0]["signature"], findings[0]["signature"])

    def test_value_divergences_split_by_producer(self):
        # Run 48941805156 filed 16 value/value divergences under one
        # signature (#1144); each producing builtin now gets its own finding.
        sources = ["return function_info();", "x = 1; return function_info();", "return callers();"]
        toast = ['=> {"F00001", "value", {{"run_gc", 0, 0, {}}}}', '=> {"F00002", "value", {{"run_gc", 0, 0, {}}}}',
                 '=> {"F00003", "value", {{#-1, "eval", #-1, #-1, #3}}}']
        barn = ['=> {"F00001", "value", {{"abs", 1, 1, {-2}}}}', '=> {"F00002", "value", {{"abs", 1, 1, {-2}}}}',
                '=> {"F00003", "value", {}}']
        code, _, text = self.run_campaign(toast, barn, sources=sources)
        self.assertEqual(code, 1)
        self.assertEqual(text.count("- signature: toast value / barn value from function_info()"), 2)
        self.assertEqual(text.count("- signature: toast value / barn value from callers()"), 1)
        findings = fuzz_report.report(text, "./scripts", "ToastDifferential", "commit")
        self.assertEqual([f["input_text"] for f in findings], ["return function_info();", "return callers();"])
        self.assertEqual(len({f["signature"] for f in findings}), 2)

    def test_deterministic_exception_message_and_value_each_cause_a_divergence(self):
        toast = ['=> {"F00001", "raised", E_INVARG, "Invalid character in encoded data", "@@@@"}',
                 '=> {"F00002", "raised", E_INVARG, "Invalid character in encoded data", "@@@@"}']
        barn = ['=> {"F00001", "raised", E_INVARG, "Invalid argument", "@@@@"}',
                '=> {"F00002", "raised", E_INVARG, "Invalid character in encoded data", 0}']
        code, data, text = self.run_campaign(toast, barn)
        self.assertEqual(code, 1)
        self.assertEqual(data["summary"]["counts"], {"divergence": 2})
        self.assertEqual(text.count("- signature: toast raised E_INVARG / barn raised E_INVARG"), 2)
        self.assertIn('raised E_INVARG, "Invalid character in encoded data", "@@@@"', text)

    def test_real_completed_output_counts_and_both_aborted_is_partial(self):
        # A completed keyed value taken from the existing real Barn transcript.
        completed = results(BARN_STDOUT)[1]
        aborted = results(TOAST_STDOUT)[-1]
        code, data, _ = self.run_campaign([completed, aborted], [completed, aborted], {"fork": 2})
        self.assertEqual(code, 0)
        self.assertEqual(data["summary"]["completed_pairs"], 1)
        self.assertEqual(data["summary"]["loaded"], 4)
        self.assertEqual(data["summary"]["excluded"], 2)
        self.assertTrue(data["summary"]["partial"])

    def test_completed_match_and_raised_error_are_comparisons(self):
        completed = results(TOAST_STDOUT)[1:3]
        code, data, _ = self.run_campaign(completed, completed)
        self.assertEqual(code, 0)
        self.assertEqual(data["summary"]["completed_pairs"], 2)
        self.assertFalse(data["summary"]["partial"])

    def test_divergence_remains_a_hard_error(self):
        code, data, _ = self.run_campaign([results(TOAST_STDOUT)[1]], [results(BARN_STDOUT)[1]])
        self.assertEqual(code, 1)
        self.assertEqual(data["summary"]["completed_pairs"], 1)
        self.assertEqual(data["summary"]["outcome"], "divergence")

    def test_one_sided_abort_is_inconclusive(self):
        completed = results(BARN_STDOUT)[1]
        code, data, _ = self.run_campaign([completed], [BARN_ABORT])
        self.assertEqual(code, 2)
        self.assertEqual(data["rows"][0]["kind"], "aborted on barn")

    def test_malformed_and_wrong_key_output_remains_unknown(self):
        # A top-level Barn error other than its tick/seconds abort escaped the
        # probe's `except e (ANY)`: never an abort.
        for malformed in ('=> {"F00002", "value", 1}', '=> {"F00001", "value"', "Error: native failure",
                          "Error: E_TYPE"):
            with self.subTest(malformed=malformed):
                completed = results(BARN_STDOUT)[1]
                code, data, _ = self.run_campaign([completed], [malformed])
                self.assertEqual(code, 2)
                self.assertEqual(data["summary"]["unknown_pairs"], 1)
                self.assertEqual(data["rows"][0]["barn_raw"], malformed)

    def test_incomplete_lane_retains_records_and_is_inconclusive(self):
        completed = results(BARN_STDOUT)[1]
        code, data, _ = self.run_campaign([completed], [])
        self.assertEqual(code, 2)
        self.assertEqual(data["summary"]["completed_pairs"], 0)
        self.assertTrue(data["summary"]["record_errors"])
        self.assertEqual(data["records"]["toast"], ["=> 0", completed])

    def test_recovered_panic_is_divergence_even_without_completed_pair(self):
        code, data, _ = self.run_campaign(["=> *Aborted*"], [results(BARN_STDOUT)[3]])
        self.assertEqual(code, 1)
        self.assertEqual(data["summary"]["completed_pairs"], 0)
        self.assertEqual(data["rows"][0]["barn_raw"], "Error: internal error: boom")

    def test_toast_timeout_with_barn_abort_is_recorded_and_others_compared(self):
        # Issue #668: `n = 1; while o (n) endwhile` never returns on the
        # pinned Toast and Barn aborts it on ticks.
        completed = value("F00001")
        code, data, report = self.run_campaign([completed, HANG, value("F00003")],
                                               [completed, BARN_ABORT, value("F00003")])
        self.assertEqual(code, 0)
        summary = data["summary"]
        self.assertEqual(summary["outcome"], "success")
        self.assertEqual(summary["completed_pairs"], 2)
        self.assertEqual(summary["timeouts"], {"toast": ["F00002"], "barn": []})
        self.assertTrue(summary["partial"])
        row = data["rows"][1]
        self.assertEqual(row["kind"], "aborted on both")
        self.assertEqual((row["toast_timed_out"], row["barn_timed_out"]), (True, False))
        self.assertEqual(row["toast_raw"], TIMED_OUT)
        self.assertIn("## timed out on toast (1)", report)

    def test_toast_timeout_with_barn_value_is_inconclusive(self):
        code, data, _ = self.run_campaign([HANG], [value("F00001")])
        self.assertEqual(code, 2)
        self.assertEqual(data["rows"][0]["kind"], "aborted on toast")
        self.assertEqual(data["summary"]["timeouts"], {"toast": ["F00001"], "barn": []})

    def test_timeout_on_both_engines(self):
        code, data, _ = self.run_campaign([value("F00001"), HANG], [value("F00001"), HANG])
        self.assertEqual(code, 0)
        self.assertEqual(data["rows"][1]["kind"], "aborted on both")
        self.assertEqual(data["summary"]["timeouts"], {"toast": ["F00002"], "barn": ["F00002"]})

    def test_toast_abort_with_barn_tick_abort_is_aborted_on_both(self):
        # Run 48941805156: 2122 probes Toast printed "=> *Aborted*" for and
        # Barn "Error: E_MAXREC" were "unknown", making the run inconclusive.
        completed = value("F00001")
        code, data, _ = self.run_campaign([completed, results(TOAST_STDOUT)[-1]], [completed, BARN_ABORT])
        self.assertEqual(code, 0)
        self.assertEqual(data["rows"][1]["kind"], "aborted on both")
        self.assertEqual(data["summary"]["unknown_pairs"], 0)
        self.assertEqual(data["summary"]["outcome"], "success")

    def test_endless_suspending_program_does_not_spoil_the_run(self):
        # Run 51540172093: `while (x) yin(); endwhile`. Toast's emergency mode
        # stops at the first suspension, and Barn resumes it until it is killed.
        completed, suspended = value("F00001"), "=> *Suspended*"
        for barn in (HANG, BARN_ABORT):
            with self.subTest(barn=barn):
                code, data, _ = self.run_campaign([completed, suspended], [completed, barn])
                self.assertEqual((code, data["rows"][1]["kind"]), (0, "aborted on both"))
        # Barn's result has nothing on Toast to be compared with.
        code, data, _ = self.run_campaign([completed, suspended], [completed, value("F00002")])
        self.assertEqual((code, data["rows"][1]["kind"]), (2, "unknown"))

    def test_toast_crash_with_barn_tick_abort_is_aborted_on_both(self):
        # Run 48941805156: 707 probes Toast panicked on and Barn aborted on
        # ticks were "unknown".
        completed = value("F00001")
        code, data, _ = self.run_campaign([completed, CRASH], [completed, BARN_ABORT])
        self.assertEqual(code, 0)
        self.assertEqual(data["summary"]["crashed"], {"toast": ["F00002"], "barn": []})
        self.assertEqual(data["rows"][1]["kind"], "aborted on both")
        self.assertEqual(data["rows"][1]["toast_raw"], CRASHED)
        self.assertEqual(data["summary"]["outcome"], "success")

    def test_barn_tick_abort_with_toast_value_is_aborted_on_barn(self):
        code, data, _ = self.run_campaign([value("F00001")], [BARN_ABORT])
        self.assertEqual(code, 2)
        self.assertEqual(data["rows"][0]["kind"], "aborted on barn")

    def test_toast_crash_with_barn_result_is_its_own_kind_and_not_inconclusive(self):
        # Run 48941805156: Toast panicked (exit 134, "*** PANIC:") on probes
        # Barn answered, e.g. MAPINSERT on `return ([])[[^ -> 1]];`. Those
        # Toast bugs are reported upstream; they are listed, not compared, and
        # do not keep the run red.
        completed = value("F00001")
        raised = '=> {"F00002", "raised", E_TYPE, "Type mismatch", 0}'
        code, data, report = self.run_campaign([completed, CRASH], [completed, raised])
        self.assertEqual(code, 0)
        summary = data["summary"]
        self.assertEqual(summary["outcome"], "success")
        self.assertEqual(data["rows"][1]["kind"], "toast crashed")
        self.assertEqual(summary["counts"], {"match": 1, "toast crashed": 1})
        self.assertEqual(summary["toast_crashed_pairs"], 1)
        self.assertEqual(summary["aborted_pairs"], 0)
        self.assertIn("## toast crashed (1)", report)
        self.assertIn("- Toast crashed with a Barn result (known Toast bugs, not compared): 1", self.log)
        self.assertIn("## toast crashed (1)", self.log)

    def test_toast_crash_does_not_hide_a_barn_panic(self):
        code, data, _ = self.run_campaign([value("F00001"), CRASH],
                                          [value("F00001"), results(BARN_STDOUT)[3]])
        self.assertEqual(code, 1)
        self.assertEqual(data["rows"][1]["kind"], "divergence")
        self.assertEqual(data["summary"]["recovered_panics"], ["Error: internal error: boom"])

    def test_toast_timeout_with_barn_result_stays_inconclusive_beside_a_crash(self):
        code, data, _ = self.run_campaign([value("F00001"), CRASH, HANG],
                                          [value("F00001"), value("F00002"), value("F00003")])
        self.assertEqual(code, 2)
        self.assertEqual([row["kind"] for row in data["rows"]], ["match", "toast crashed", "aborted on toast"])
        self.assertEqual(data["summary"]["outcome"], "inconclusive")

    def test_toast_crash_source_stays_out_of_the_job_log(self):
        # Barn is public and the Toast crash is not fixed upstream yet: the
        # job log names the crashing row, the artifact keeps its program.
        crash_source = "n = 0; while (1) `n ! ANY'; endwhile"
        code, data, report = self.run_campaign(
            [value("F00001"), CRASH], [value("F00001"), BARN_ABORT],
            sources=["return 0;", crash_source], choices={1: "deadbeef"})
        self.assertEqual(code, 0)
        self.assertIn("### F00002 `1`", self.log)
        self.assertIn("## aborted on both (1)", self.log)
        self.assertNotIn(crash_source, self.log)
        self.assertNotIn("deadbeef", self.log)
        self.assertIn(crash_source, report)
        self.assertIn("deadbeef", report)
        self.assertEqual(data["rows"][1]["source"], crash_source)

    def test_toast_crash_with_barn_panic_is_filed_without_its_source(self):
        crash_source = "return ([])[[^ -> 1]];"
        toast = [CRASH, '=> {"F00002", "raised", E_RANGE}']
        barn = [results(BARN_STDOUT)[3], '=> {"F00002", "raised", E_TYPE}']
        code, data, report = self.run_campaign(toast, barn, sources=[crash_source, "return 1;"])
        self.assertEqual(code, 1)
        self.assertEqual(data["summary"]["counts"], {"divergence": 2})
        self.assertNotIn(crash_source, self.log)
        self.assertIn(crash_source, report)
        findings = fuzz_report.report(self.log, "./scripts", "ToastDifferential", "commit")
        self.assertEqual(len(findings), 2)
        self.assertTrue(all(f["kind"] == "divergence" for f in findings))
        self.assertFalse(any(crash_source in json.dumps(f) for f in findings))
        self.assertEqual(findings[1]["input_text"], "return 1;")
        self.assertIn("Error: internal error: boom", findings[0]["first_error"])

    def test_record_count_error_cannot_hide_recovered_panic(self):
        panic = results(BARN_STDOUT)[3]
        code, data, _ = self.run_campaign([results(BARN_STDOUT)[1]], [panic, BARN_ABORT])
        self.assertEqual(code, 1)
        self.assertTrue(data["summary"]["record_errors"])
        self.assertEqual(data["summary"]["recovered_panics"], [panic])


if __name__ == "__main__":
    unittest.main()
