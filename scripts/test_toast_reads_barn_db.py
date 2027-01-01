import contextlib
import io
import json
import os
import re
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

import bench_differ
import fuzz_report
from fuzz_differential import MAX_LINE, iter_results, results
from toast_reads_barn_db import (BARN_FORM, DATA_READ_MARKER, exporter_inputs, failure_line, REPAIR_RE, RECORD_RE, SEEDS, TOAST_TASKS_RE, barn_form_tasks,
                                 divergence_section, first_difference, go_formats, load_worlds,
                                 object_count, order_worlds, parse_literal, public_reason, same_record, walk_inputs)
import toast_reads_barn_db

# Excerpt of the toast lane of a real local run (seed action-0, 2026-11-20).
TOAST_STDOUT = """
LambdaMOO Emergency Holographic Wizard Mode
-------------------------------------------
"Please state the nature of the wizardly emergency..."
(Type `help' for assistance.)

** Now running emergency commands as #3 ...

=> 0
=> {"M0", #10}
=> {"O0", "System Object", #3, {0, 0, 0, 1, 0, 0}, {#1}, #-1, {}}
Bye.  (saving database)

TOAST TASKS 1 queued tasks
TOAST TASKS 1 suspended tasks
TOAST TASKS 0 interrupted tasks
"""


class WalkTest(unittest.TestCase):
    def test_database_command_reports_planted_difference_as_counts_only(self):
        with tempfile.TemporaryDirectory() as temp:
            output = Path(temp)
            source = output / "fixture.db"
            source.write_text("synthetic fixture", encoding="utf-8")
            args = SimpleNamespace(path=source, out=output, toast=Path("toast"), toast_loadable=False,
                                   exporter=None, promote_numbers=False)
            for lane in ("barn", "toast"):
                (output / f"{lane}_stdout.txt").write_text(
                    f'=> 0\n=> {{"M0", #0}}\n=> {{"P0", "synthetic {lane} property"}}\n', encoding="utf-8")
            case = {"findings": []}
            toast_reads_barn_db.compare_walk(case, output, 3, 0, keep_details=False)
            self.assertEqual(case["findings"], [{"kind": "walk", "counts": {"P": 1}}])
            stdout = io.StringIO()
            with patch.object(toast_reads_barn_db, "go_formats", return_value=[]), \
                 patch.object(toast_reads_barn_db, "run_case", return_value=case), \
                 contextlib.redirect_stdout(stdout):
                status = toast_reads_barn_db.database_main(args, Path("barn"), [])

            self.assertEqual(status, 1)
            summary = json.loads((output / "results.json").read_text(encoding="utf-8"))["summary"]
            self.assertEqual(summary["outcome"], "divergence")
            self.assertEqual(summary["differing records"], {"P": 1})
            self.assertIn('"P": 1', stdout.getvalue())
            self.assertNotIn("synthetic barn property", stdout.getvalue())
            self.assertNotIn("synthetic toast property", stdout.getvalue())

    def test_walk_keeps_generated_world_details_and_detects_missing_records(self):
        with tempfile.TemporaryDirectory() as temp:
            work = Path(temp)
            barn, toast = work / "barn_stdout.txt", work / "toast_stdout.txt"
            initial = '=> 0\n=> {"M0", #0}\n'
            barn.write_bytes((initial + '=> {"V0", "barn\nbody"}\n').replace("\n", "\r\n").encode())
            toast.write_text('Toast banner\n' + initial + '=> {"V0", "toast\nbody"}\nBye.\n', encoding="utf-8")
            case = {"findings": []}
            toast_reads_barn_db.compare_walk(case, work, 3, 0, keep_details=True)
            self.assertEqual(case["records"], 2)
            self.assertEqual(case["objects"], 1)
            self.assertEqual(case["findings"], [{"kind": "walk", "counts": {"V": 1}, "records": [
                {"input": 2, "key": "V0", "kind": "V", "toast": '=> {"V0", "toast\nbody"}',
                 "barn": '=> {"V0", "barn\nbody"}'},
            ]}])

            toast.write_text(initial, encoding="utf-8")
            case = {"findings": []}
            toast_reads_barn_db.compare_walk(case, work, 3, 0, keep_details=False)
            self.assertEqual(case, {"findings": [], "error": "result records: toast 2, barn 3, inputs 3"})

    def test_every_input_fits_one_emergency_line(self):
        lines = walk_inputs(99999)
        self.assertEqual(len(lines), 2 + 3 * 100000)
        self.assertLessEqual(max(len(";;" + line) for line in lines), MAX_LINE)

    def test_walk_lifts_the_world_value_size_limits(self):
        # Mongoose #42804's property record is 82 MB: under the world's own
        # max_list_value_bytes Toast aborted and Barn raised E_MAXREC.
        first = walk_inputs(0)[0]
        for name in ("max_string_concat", "max_list_value_bytes", "max_map_value_bytes"):
            self.assertIn(f'"{name}"', first)
            self.assertIn(f"$server_options.{name} = 0;", first)
        self.assertTrue(first.endswith("return load_server_options();"))

    def test_walk_never_calls_the_worlds_lag_hook(self):
        # Mongoose's #0:handle_lagging_task announces a slow input to its
        # wizards, which changed the world in the slower engine only.
        self.assertIn("$server_options.task_lag_threshold = 0.0;", walk_inputs(0)[0])

    def test_walk_clears_protect_flags_before_adding_properties(self):
        # Mongoose's #0:bf_add_property announces an event that queues a
        # delivery keyed by task ids into a property the walk reads.
        first = walk_inputs(0)[0]
        clear = first.index("$server_options.(p) = 0;")
        reload = first.index("load_server_options();", clear)
        self.assertLess(reload, first.index("add_property("))
        self.assertIn('index(p, "protect_") == 1', first)

    def test_inputs_name_each_object_and_kind(self):
        lines = walk_inputs(1)
        self.assertEqual(lines[1], 'return {"M0", max_object()};')
        for line, key in zip(lines[2:], ["O0", "P0", "V0", "O1", "P1", "V1"]):
            self.assertIn(f'o = #{key[1:]};', line)
            self.assertIn(f'return {{"{key}", ', line)
            # An error in one engine is a printed result, not a lost record.
            self.assertIn(f'except e (ANY) return {{"{key}", "raised", e[1], e[2]}}; endtry', line)

    def test_toast_records_and_task_counts_parse(self):
        records = results(TOAST_STDOUT)
        self.assertEqual(records[1], '=> {"M0", #10}')
        self.assertEqual(RECORD_RE.fullmatch(records[2]).groups()[:2], ("O", "0"))
        self.assertEqual(TOAST_TASKS_RE.findall(TOAST_STDOUT),
                         [("1", "queued"), ("1", "suspended"), ("0", "interrupted")])

    def test_record_stream_yields_before_fetching_the_rest(self):
        def transcript():
            yield "banner\n"
            yield '=> {"P0", "first\n'
            yield 'record"}\n'
            yield "#0 <- outside the result\n"
            yield "notification continuation\n"
            yield "=> second\n"
            yield "-- skipped\n"
            yield "Bye.\n"

        source = transcript()
        records = iter_results(source)
        self.assertEqual(next(records), '=> {"P0", "first\nrecord"}')
        self.assertEqual(next(source), "notification continuation\n")
        self.assertEqual(list(records), ["=> second"])

    def test_repair_lines_exclude_phase_banners(self):
        self.assertIsNone(REPAIR_RE.search("Nov 20 22:45:12: VALIDATE: Phase 1: Check for invalid objects ..."))
        self.assertIsNone(REPAIR_RE.search("Nov 20 22:45:12: VALIDATE: Check for self-referential waifs ..."))
        self.assertIsNone(REPAIR_RE.search("Nov 20 23:01:02: VALIDATE: Done through #10000 ..."))
        self.assertIsNotNone(REPAIR_RE.search("VALIDATE: #3 not in it's location's (#2) contents."))


class RecordTest(unittest.TestCase):
    # A P record of the walk: {definer, name, info, clear, toliteral(value)}.
    @staticmethod
    def p_record(literal: str) -> str:
        quoted = literal.replace("\\", "\\\\").replace('"', '\\"')
        return '=> {"P4", {{#4, "m", {#3, "r"}, 0, "' + quoted + '"}}}'

    def test_waif_keys_in_any_order_are_the_same(self):
        a, b = "[[class = #5, owner = #3]]", "[[class = #9, owner = #3]]"
        toast = self.p_record(f'[1 -> 2, "k" -> {{1.5}}, {a} -> "x", {b} -> ["s" -> 1]]')
        barn = self.p_record(f'[1 -> 2, "k" -> {{1.5}}, {b} -> ["s" -> 1], {a} -> "x"]')
        self.assertNotEqual(toast, barn)
        self.assertTrue(same_record(toast, barn))
        anon = self.p_record('[*anonymous* -> 1, *anonymous* -> 2]')
        self.assertTrue(same_record(anon, self.p_record('[*anonymous* -> 2, *anonymous* -> 1]')))

    def test_other_differences_stay(self):
        a, b = "[[class = #5, owner = #3]]", "[[class = #9, owner = #3]]"
        # Ordinary keys keep their order; a waif's value still counts.
        self.assertFalse(same_record(self.p_record('[1 -> 2, 3 -> 4]'), self.p_record('[3 -> 4, 1 -> 2]')))
        self.assertFalse(same_record(self.p_record(f'[{a} -> 1, {b} -> 2]'),
                                     self.p_record(f'[{a} -> 2, {b} -> 1]')))
        # Not a P record, or not parseable: compared as text.
        self.assertFalse(same_record('=> {"O4", "x"}', '=> {"O4", "y"}'))
        self.assertFalse(same_record(self.p_record("[" + a + " -> 1"), self.p_record("[" + a + " -> 1 ")))
        self.assertFalse(same_record('=> {"P4", "raised", E_PROPNF, "x"}', self.p_record("1")))

    def test_parse_literal_reads_toliteral_spellings(self):
        value = parse_literal('{1, -2, 1.5e+30, "a\\"b", #-1, E_PERM, *anonymous*, true, [], {}, '
                              '[[class = #1, owner = #3]]}')
        self.assertEqual(value[0], "list")
        self.assertEqual(len(value[1]), 11)
        self.assertEqual(value[1][10], ("waif", ("atom", "#1"), ("atom", "#3")))


class FailureTest(unittest.TestCase):
    SCRIPT = Path(__file__).resolve().parent / "toast_reads_barn_db.py"

    def test_failure_line_hides_the_message_only_after_data_is_read(self):
        error = FileNotFoundError(2, "No such file", "/tmp/x/barn.db.new")
        self.assertEqual(failure_line(error, False),
                         "- harness failure before the database was read: FileNotFoundError: "
                         "[Errno 2] No such file: '/tmp/x/barn.db.new'")
        line = failure_line(KeyError("a player's property"), True)
        self.assertEqual(line, "- harness failure after the engines began reading the database: "
                               "KeyError (message not shown)")
        self.assertNotIn("player", line)

    def test_missing_inputs_print_fixed_reasons_on_stdout(self):
        with tempfile.TemporaryDirectory() as tmp:
            out = Path(tmp) / "out"
            proc = subprocess.run([sys.executable, str(self.SCRIPT), "database", str(Path(tmp) / "none.db"),
                                   "--toast", str(Path(tmp) / "moo"), "--barn-linux", str(Path(tmp) / "barn"),
                                   "--out", str(out)], capture_output=True, text=True)
            self.assertEqual(proc.returncode, 2)
            self.assertIn(f"- harness failure before the database was read: input database "
                          f"{Path(tmp) / 'none.db'} is not a file", proc.stdout)
            self.assertIn(f"--barn-linux {Path(tmp) / 'barn'} is not a file", proc.stdout)
            self.assertFalse((out / DATA_READ_MARKER).exists())

    def test_workflow_shows_error_output_only_before_the_marker(self):
        workflow = (self.SCRIPT.parent.parent / ".github/workflows/toast-reads-mongoose-checkpoint.yml").read_text(
            encoding="utf-8")
        self.assertIn(f'if [ -e "$RUNNER_TEMP/trbd/out/{DATA_READ_MARKER}" ]; then', workflow)
        self.assertIn('--out "$RUNNER_TEMP/trbd/out"', workflow)


class FileTest(unittest.TestCase):
    def test_object_count_follows_headers_in_order(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "x.db"
            # "#7" and "#2" in a task's strings before the objects do not count;
            # a recycled slot does.
            path.write_bytes(b"header\n#7\n#0\n#0\nname\n# 1 recycled\n#2\n#0:0\n#3\r\n#5\n")
            self.assertEqual(object_count(path), 3)

    def test_object_count_includes_anonymous_batches(self):
        # write_db_file writes the permanent objects ("2", #0, #1), then each
        # batch of anonymous objects numbered on from them ("1", #2), then "0".
        # The Mongoose dump's Barn checkpoint has such a batch of 2072.
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "x.db"
            path.write_bytes(b"2\n#0\nname\n#1\nname\n1\n#2\nname\n0\n0\n")
            self.assertEqual(object_count(path), 2)

    def test_barn_form_tasks_read_from_the_json_log(self):
        with tempfile.TemporaryDirectory() as tmp:
            log = Path(tmp) / "latest.jsonl"
            log.write_text("\n".join([
                json.dumps({"level": "WARN", "msg": "#0 not in it's parent's (#1) children"}),
                "not json",
                json.dumps({"level": "WARN", "msg": BARN_FORM, "task_id": 2, "reason": "frame 0 (#0:): x"}),
            ]), encoding="utf-8")
            self.assertEqual(barn_form_tasks(Path(tmp)), [{"task_id": 2, "reason": "frame 0 (#0:): x"}])

    def test_public_reason_shows_only_go_format_strings(self):
        formats = go_formats()
        reason = "frame 0 (#123:secret_verb): call has no Toast continuation in the frame's vector"
        shown = public_reason(reason, formats)
        self.assertNotIn("123", shown)
        self.assertNotIn("secret_verb", shown)
        self.assertTrue(shown.endswith("call has no Toast continuation in the frame's vector"), shown)
        self.assertEqual(public_reason("player Alice's own words", formats),
                         "(not a fixed string in the Go source; not shown)")

    def test_first_difference_starts_near_it(self):
        toast, barn = first_difference("x" * 100 + "toast", "x" * 100 + "barn!")
        self.assertTrue(toast.startswith("...") and toast.endswith("toast"))
        self.assertTrue(barn.endswith("barn!"))


class ExporterTest(unittest.TestCase):
    VERBS = [["export", ["this", "none", "this"], ['"Say \\"hi\\".";', "this:emit(this.special_match);", "this.lines = {};"]],
             ["emit gone", ["this", "none", "this"], ["return 0;"]],
             ["emit", ["this", "none", "this"], ["this:notify();", "return this.context == this.owner;"]],
             ["upload", ["this", "none", "this"], ["return this.auth_token;"]]]

    def test_installs_only_what_export_reaches(self):
        inputs = exporter_inputs(self.VERBS, [["special_match", '"a\\\\d"'], ["schema_version", "2"],
                                              ["builtin_props", '{"name", "owner"}']])
        text = "\n".join(inputs)
        self.assertIn('"special_match", "a\\\\d", ', text)
        self.assertIn('"context", {}, ', text)
        self.assertIn('{@$porting_utils.lines, "\\"Say \\\\\\"hi\\\\\\".\\";"}', text)
        self.assertIn('set_verb_code($porting_utils, "emit", ', text)
        for absent in ("upload", "auth_token", "schema_version", '"owner"', "emit gone"):
            self.assertNotIn(absent, text)

    def test_lanes_keep_the_exported_file(self):
        lanes = bench_differ.lane_scripts(Path("in.db"), Path("barn"), "/opt/moo", Path("b"), Path("t"),
                                          keep_file=("world.jsonl", Path("out")))
        for lane, script in lanes.items():
            self.assertIn('mkdir "$d/files"', script)
            self.assertTrue(re.search(rf'&& mv "\$d/files/world.jsonl" \S*out/{lane}_world.jsonl$', script), script)

    def test_a_differing_export_is_a_finding(self):
        with tempfile.TemporaryDirectory() as directory:
            paths = [Path(directory) / name for name in "ab"]
            for path, value in zip(paths, ("1", "2")):
                path.write_text(json.dumps({"id": "#1", "type": "object", "name": value}, separators=(",", ":")) + "\n",
                                encoding="utf-8")
            case = {"findings": []}
            toast_reads_barn_db.compare_export(case, "x", *paths, world_only=True, keep_details=False)
        self.assertEqual(case["findings"], [{"kind": "export: x", "counts": {"object .name": 1}}])
        self.assertEqual(case["exports"], {"x": {"records": [1, 1], "renumbered": 0}})

    def test_an_installed_exporter_never_reaches_the_output(self):
        # --out is uploaded from a public repository; the exporter is private.
        exporter = ['$porting_utils.lines = {"PRIVATE SOURCE"}; return 0;']
        inputs = len(walk_inputs(1)) + len(exporter) + len(toast_reads_barn_db.EXPORT_INPUTS)

        def attempt(out: Path, failure: str) -> dict:
            source, work = out.parent / "source.db", out / "W1"
            source.write_text("#0\n#1\n", encoding="utf-8")

            def lanes(db, barn, toast, barn_in, toast_in, *, keep_file=None, **_):
                return {lane: f"{lane}|{path}|{keep_file[1] if keep_file else ''}"
                        for lane, path in (("barn", barn_in), ("toast", toast_in))}

            def run(script, timeout, stdout=None, stderr=None):
                if "offline-checkpoint" in script:
                    (work / "barn.db.new").write_text("#0\n#1\n", encoding="utf-8")
                    return SimpleNamespace(returncode=0, stderr="", stdout=(
                        "read: 0 queued, 0 suspended or interrupted tasks\n"
                        "wrote x: 0 queued, 0 suspended or interrupted tasks\n"))
                if "TOAST TASKS" in script:
                    stdout.write(b"TOAST TASKS 0 queued tasks\n")
                    return SimpleNamespace(returncode=0)
                lane, path, kept = script.removeprefix("export GOMEMLIMIT=6GiB; ").split("|")
                self.assertIn("PRIVATE SOURCE", Path(path).read_text(encoding="utf-8"))
                code = "changed" if failure == "exports differ" and lane == "barn" else "PRIVATE SOURCE"
                (Path(kept) / f"{lane}_world.jsonl").write_text(
                    json.dumps({"id": "#1", "code": code, "type": "object"}) + "\n", encoding="utf-8")
                if failure == f"{lane} is killed":
                    raise KeyboardInterrupt
                records = ["=> 0", '=> {"M0", #1}'] + ["=> 0"] * (inputs - 2)
                stdout.write("\n".join(records[failure == f"{lane} loses a record":]).encode() + b"\n")
                return SimpleNamespace(returncode=int(failure == f"{lane} fails"))

            with patch.object(toast_reads_barn_db, "run_wsl", run), \
                 patch.object(toast_reads_barn_db, "lane_scripts", lanes), \
                 patch.object(toast_reads_barn_db, "check_setup"):
                return toast_reads_barn_db.run_case("W1", source, work, source, "toast", "return 0;",
                                                    Path("checker"), exporter=exporter)

        for failure, findings in (("", 0), ("toast fails", 1), ("barn fails", None), ("barn loses a record", None),
                                  ("exports differ", 1), ("toast is killed", None)):
            with self.subTest(failure=failure), tempfile.TemporaryDirectory() as temp:
                out = Path(temp) / "out"
                if failure == "toast is killed":
                    with self.assertRaises(KeyboardInterrupt):
                        attempt(out, failure)
                else:
                    case = attempt(out, failure)
                    self.assertEqual("error" in case, findings is None, case)
                    self.assertEqual(len(case["findings"]), findings or 0, case)
                files = [path for path in out.rglob("*") if path.is_file()]
                self.assertIn("barn_in.txt", [path.name for path in files])
                self.assertEqual([path.name for path in files if b"PRIVATE SOURCE" in path.read_bytes()], [])


class ReportTest(unittest.TestCase):
    def test_fuzz_report_reads_a_failed_world_as_a_divergence(self):
        case = {"name": "W00001", "origin": "seed:action-0", "choices": "007f0000",
                "source": "ancestor = create(#2);\nreturn 1;\n",
                "file": {"size": 4409, "sha256": "ab" * 32},
                "findings": [{"kind": "walk", "records": [{"key": "O0", "kind": "O",
                                                           "toast": '=> {"O0", "Planted Object"}',
                                                           "barn": '=> {"O0", "System Object"}'}]}]}
        text = "\n".join(["# Toast reads Barn-written databases", ""] + divergence_section([case]))
        result = fuzz_report.report(text, "./scripts", "ToastReadsBarnDatabase", "c0ffee")[0]
        self.assertEqual(result["kind"], "divergence")
        self.assertEqual(result["input_path"], "seed:action-0")
        self.assertIn("ancestor = create(#2);", result["input_text"])
        self.assertIn("Planted", result["first_error"])

    def test_each_kind_of_finding_reports(self):
        base = {"name": "W00001", "origin": "o", "source": "return 1;", "file": {"size": 1, "sha256": "0"},
                "tasks": {"barn wrote": [1, 1], "toast read": [1, 0]}}
        for finding in ({"kind": "barn-form task", "tasks": [{"task_id": 2, "reason": "r"}]},
                        {"kind": "toast refused the file", "exit": 1, "log": ["*** DB_LOAD: Cannot load database!"]},
                        {"kind": "toast repaired the file", "log": ["VALIDATE: x"]},
                        {"kind": "export: x", "counts": {"object .name": 1}, "records": [["object", "#1", "#1", ".name"]]},
                        {"kind": "task counts", "counts": base["tasks"]}):
            text = "\n".join(divergence_section([{**base, "findings": [finding]}]))
            self.assertEqual(fuzz_report.report(text, "./scripts", "T", "c")[0]["kind"], "divergence", finding)


class SeedTest(unittest.TestCase):
    def test_setup_requires_the_generated_tasks_and_marker(self):
        root = Path(__file__).resolve().parents[1]
        with tempfile.TemporaryDirectory() as tmp:
            work = Path(tmp)
            barn = work / ("barn.exe" if os.name == "nt" else "barn")
            subprocess.run(["go", "build", "-o", barn, "./cmd/barn"], cwd=root, check=True)
            checker = toast_reads_barn_db.build_world_checker(work)
            source = load_worlds([])[0]["source"]
            for name, program, expected in [
                ("complete", source, None),
                ("yield", "suspend(0); return 1 / 0;", "E_DIV"),
                ("missing", "fork (3600) return 1; endfork suspend();", "marker"),
                ("wrong-id", source.replace("{task_id(), delayed}", "{task_id(), delayed + 1}"), "queued"),
            ]:
                with self.subTest(name=name):
                    db = work / (name + ".db")
                    db.write_bytes((root / "Test_conf.db").read_bytes())
                    run = work / "world.moo"
                    run.write_text(program, encoding="utf-8")
                    log = work / name
                    writer = subprocess.run([barn, "offline-checkpoint", "--db", db, "--run", run,
                                             "--log-dir", log, "--log-level=warn"], capture_output=True, text=True)
                    case = {}
                    toast_reads_barn_db.check_setup(case, writer, log, Path(str(db) + ".new"), checker)
                    if expected:
                        self.assertIn(expected, case["error"], case)
                        self.assertEqual(case["setup"]["status"], "incomplete")
                    else:
                        self.assertNotIn("error", case)
                        self.assertEqual(case["setup"]["status"], "complete")

    def test_seeds_render_as_toast_worlds(self):
        worlds = load_worlds([])
        self.assertEqual([w["origin"] for w in worlds], [f"seed:{p.name}" for p in sorted(SEEDS.iterdir())])
        for world in worlds:
            self.assertIn("fork delayed (3600)", world["source"], world["origin"])
            self.assertIn("{task_id(), delayed}", world["source"])
            self.assertTrue(world["source"].rstrip().endswith("suspend();\nreturn observations;"))
        text = next(w for w in worlds if w["origin"] == "seed:text-utf8")["source"]
        # One to four UTF-8 bytes per character, in a value, a name and verb code.
        self.assertIn('child.text = "ü€😀é";', text)
        self.assertIn('ancestor.name = "ü€😀é";', text)
        self.assertTrue(re.search(r'set_verb_code\(child, "read_value", .*ü€😀é', text))


class DeadlineTest(unittest.TestCase):
    """A corpus larger than the step's time limit must still end with results
    (run 45396507340 timed out at its 4,000th world and wrote none)."""

    WORLDS = [{"origin": "seed:a", "source": "a"}, {"origin": "seed:b", "source": "b"},
              *({"origin": f"/corpus/{i:02x}", "source": str(i)} for i in range(40))]

    def test_seeds_first_then_corpus_by_seed_hash(self):
        first, second = order_worlds(self.WORLDS, "1"), order_worlds(self.WORLDS, "2")
        self.assertEqual([w["origin"] for w in first[:2]], ["seed:a", "seed:b"])
        self.assertEqual(sorted(w["origin"] for w in first), sorted(w["origin"] for w in self.WORLDS))
        self.assertNotEqual(first[2:], second[2:])
        self.assertEqual(first, order_worlds(self.WORLDS, "1"))

    def test_no_world_starts_after_the_deadline_and_results_are_written(self):
        calls = []

        def fake_case(name, *_, exporter, promote_numbers):
            calls.append(name)
            return {"findings": []}

        saved = toast_reads_barn_db.load_worlds, toast_reads_barn_db.run_case
        toast_reads_barn_db.load_worlds = lambda _dirs: list(self.WORLDS)
        toast_reads_barn_db.run_case = fake_case
        try:
            with tempfile.TemporaryDirectory() as tmp:
                args = type("Args", (), {"corpus": [], "seed": "s", "minutes": 0.0, "out": Path(tmp),
                                         "db": Path(__file__), "toast": "toast", "exporter": None,
                                         "promote_numbers": False})()
                status = toast_reads_barn_db.worlds_main(args, Path("barn"), [])
                summary = json.loads((Path(tmp) / "results.json").read_text(encoding="utf-8"))["summary"]
        finally:
            toast_reads_barn_db.load_worlds, toast_reads_barn_db.run_case = saved
        self.assertEqual(calls, ["W00001"])
        self.assertEqual((status, summary["outcome"], summary["ran"], summary["worlds"]),
                         (0, "success", 1, len(self.WORLDS)))


if __name__ == "__main__":
    unittest.main()
