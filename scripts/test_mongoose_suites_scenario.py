import contextlib
import io
import json
from pathlib import Path
import sys
import tempfile
import types
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent))

import compare_suite_results as compare
import mongoose_suites_scenario as suites
from mongoose_scenario_support import ScenarioFailure


class Choose(unittest.TestCase):
    def test_shares_cover_every_suite_once(self):
        every = list(range(10, 27))
        shares = [suites.choose(every, f"{k}/4") for k in range(1, 5)]
        self.assertEqual(sorted(sum(shares, [])), every)
        self.assertEqual(suites.choose(every, "all"), every)

    def test_named_objects_must_declare_tests(self):
        self.assertEqual(suites.choose([1, 2, 3], "#3, #1"), [3, 1])
        for wanted in ("#4", "5/4"):
            with self.assertRaises(ScenarioFailure):
                suites.choose([1, 2, 3], wanted)


class Run(unittest.TestCase):
    def test_a_missing_result_line_fails_the_run(self):
        with tempfile.TemporaryDirectory() as name:
            root = Path(name)
            (root / "files").mkdir()
            (root / "suites").mkdir()
            results = root / "files" / suites.RESULTS
            options = types.SimpleNamespace(run_dir=root, deadline_seconds=5.0)
            fixture = {"files": str(root / "files"), "suites": [4, 9]}
            lines = iter([{"suite": "#4", "tests": [{"id": "test_a", "outcome": "failed"}]},
                          {"suite": "#9", "tests": [], "raised": "E_PERM: no"}])

            class Control:
                def eval(self, code, timeout):
                    row = next(lines, None)
                    if row:
                        with results.open("a", encoding="utf-8") as out:
                            out.write(json.dumps(row) + "\n")
                    return 0, []

            summary = suites.run(Control(), fixture, options)
            self.assertEqual(summary, {"completed_iterations": 1, "suites": 2, "outcomes": {"failed": 1},
                                       "raised": 1, "unfinished": 0})
            fixture["suites"] = [4, 9, 12]
            with self.assertRaises(ScenarioFailure):
                suites.run(Control(), fixture, options)


class Compare(unittest.TestCase):
    def run_dir(self, root, name, engine, tests, **row):
        directory = root / name
        (directory / "suites").mkdir(parents=True)
        (directory / "manifest-final.json").write_text(json.dumps({"engine": engine}))
        rows = [{"id": key, "outcome": outcome, "error": error, "seconds": 1.0}
                for key, (outcome, error) in tests.items()]
        (directory / "suites" / "suites.jsonl").write_text(json.dumps({"suite": "#1", "tests": rows, **row}) + "\n")
        return str(directory)

    def test_an_error_names_its_innermost_place(self):
        self.assertEqual(compare.placed("E_FILE: x", [["#5", "open", 7], ["#6", "run", 1]]), "E_FILE: x at #5:open, line 7")
        self.assertEqual(compare.placed("", []), "")

    def test_differences_other_words_and_variation_are_told_apart(self):
        passed, failed = ("passed", ""), ("failed", "E_TYPE: x")
        with tempfile.TemporaryDirectory() as name:
            root = Path(name)
            runs = [
                self.run_dir(root, "t1", "toast", {"same": passed, "worse": passed, "words": failed, "flaky": passed}),
                self.run_dir(root, "t2", "toast", {"same": passed, "worse": passed, "words": failed, "flaky": failed}),
                self.run_dir(root, "b1", "barn", {"same": passed, "worse": failed, "words": ("failed", "E_TYPE: y"),
                                                  "flaky": failed}, unfinished="gone")]
            engines, _ = compare.load([Path(run) for run in runs])
            self.assertEqual(compare.compare(engines["toast"], engines["barn"]),
                             (["#1", "#1:worse"], ["#1:words"], ["#1:flaky"]))
            with contextlib.redirect_stdout(io.StringIO()) as out:
                self.assertEqual(compare.main(runs), 1)
                self.assertEqual(compare.main(runs[:2] + [self.run_dir(root, "b2", "barn", {
                    "same": passed, "worse": passed, "words": failed, "flaky": passed})]), 0)
            self.assertIn("Barn differs: 2", out.getvalue())


if __name__ == "__main__":
    unittest.main()
