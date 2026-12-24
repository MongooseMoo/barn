"""The race hunt's reading of real race detector output, and its report."""

from pathlib import Path
import re
import tempfile
import time
import unittest

from fuzz_report import report
import race_hunt


ROOT = Path(__file__).resolve().parents[1]
# A finding log race_hunt.py wrote on 2026-12-24 for a race planted in a
# temporary package.
PLANTED = (Path(__file__).with_name("fixtures") / "race/planted.log").read_text(encoding="utf-8")
BLOCK = PLANTED[PLANTED.index("WARNING: DATA RACE"):].rstrip() + "\n"
RULE = "=" * 18 + "\n"


def test_output(*parts):
    return "-test.shuffle 7\n" + "".join(parts) + "FAIL\n"


RACED = "--- FAIL: TestRaced (0.00s)\n    testing.go:1865: race detected during execution of test\n"


class FindingsTests(unittest.TestCase):
    def test_each_race_and_each_other_failure_is_a_finding(self):
        output = test_output(RULE, BLOCK, RULE, RACED, RULE, BLOCK, RULE,
                             "--- FAIL: TestPlain (0.00s)\n    a_test.go:3: got 1\n        want 2\n2026/12/24 noise\n")
        self.assertEqual(race_hunt.findings(output), [
            ("data race", BLOCK), ("data race", BLOCK),
            ("TestPlain", "--- FAIL: TestPlain\n    a_test.go:3: got 1\n        want 2\n")])

    def test_crash_and_unexplained_exit_are_findings(self):
        crash = "panic: test timed out after 14m0s\n\ngoroutine 1 [running]:\n"
        self.assertEqual(race_hunt.findings("noise\n" + crash), [("crash", crash)])
        self.assertEqual(race_hunt.findings("noise\n"), [("exit", "noise\n")])


class ReportTests(unittest.TestCase):
    def test_race_names_both_accesses_and_its_command(self):
        [result] = report(PLANTED, "./scripts", "RaceHunt", "commit")
        self.assertEqual(result["kind"], "data race")
        self.assertEqual(result["barn_frames"][0], {
            "function": "github.com/MongooseMoo/barn/internal/planted.(*Counter).Add",
            "location": "internal/planted/planted.go:5"})
        self.assertEqual(result["repro"], "go test -race ./internal/planted -count=1 -cpu=2 -shuffle=155555738")

    def test_signature_ignores_which_access_came_first(self):
        first, second = re.search(r"(Write at .*?)\n\nPrevious (read at .*?)\n\nGoroutine", PLANTED, re.S).groups()
        swapped = PLANTED.replace(first, "R" + second[1:]).replace("Previous " + second, "Previous w" + first[1:])
        self.assertNotEqual(swapped, PLANTED)
        signatures = {report(text, "./scripts", "RaceHunt", "commit")[0]["signature"] for text in (PLANTED, swapped)}
        self.assertEqual(len(signatures), 1)
        other = PLANTED.replace("(*Counter).Get()", "(*Counter).Peek()")
        self.assertNotIn(report(other, "./scripts", "RaceHunt", "commit")[0]["signature"], signatures)


class HuntTests(unittest.TestCase):
    def hunt(self, results, package="engine"):
        """A hunt whose test runs give these (status, output) results in turn."""
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        hunt = race_hunt.Hunt(ROOT, Path(directory.name), time.monotonic() + 60, "go version test")
        results = iter(results)
        hunt.execute = lambda *_: next(results)
        hunt.run("binary", package, 2, 7)
        return hunt

    def test_a_failure_is_reported_only_when_it_repeats(self):
        failed = (1, test_output("--- FAIL: TestPlain (0.00s)\n    a_test.go:3: got 1\n"))
        once = self.hunt([failed, (0, ""), (0, ""), (0, "")])
        self.assertEqual((once.saved, [item["test"] for item in once.unconfirmed]), ([], ["TestPlain"]))
        again = self.hunt([failed, (0, ""), failed])
        self.assertEqual((len(again.saved), again.unconfirmed), (1, []))
        self.assertIn("reproduce: go test -race ./engine -count=1 -cpu=2 -shuffle=7\n--- FAIL: TestPlain",
                      (again.logs / "run-001.log").read_text(encoding="utf-8"))

    def test_a_race_is_reported_at_once_and_a_cut_run_is_not_a_failure(self):
        self.assertEqual(len(self.hunt([(1, test_output(RULE, BLOCK, RULE, RACED))]).saved), 1)
        cut = self.hunt([(None, "")])
        self.assertEqual((cut.runs, cut.saved), ([], []))

    def test_a_failed_allocation_count_is_not_a_finding_but_its_race_is(self):
        # Issue #2571: 4096=3 allocations under the race detector.
        name = "TestTraceAllocationsDoNotGrowPerArgument"
        failed = (1, test_output(f"--- FAIL: {name} (0.00s)\n    tracer_test.go:131: 1=1 4096=3\n"))
        counted = self.hunt([failed, failed], "trace")
        self.assertEqual((counted.saved, [item["test"] for item in counted.unconfirmed]), ([], [name]))
        raced = self.hunt([(1, test_output(RULE, BLOCK, RULE, RACED.replace("TestRaced", name)))], "trace")
        self.assertEqual((len(raced.saved), raced.unconfirmed), (1, []))
        self.assertFalse(race_hunt.counts_allocations(ROOT / "trace", "TestTraceWriteErrorDoesNotEmitDebugFallback"))

    def test_skipped_tests_exist(self):
        for package, name in race_hunt.MEASURING.items():
            found = [path for path in (ROOT / package).glob("*_test.go")
                     if f"func {name}(" in path.read_text(encoding="utf-8")]
            self.assertTrue(found, f"{package}: {name}")


if __name__ == "__main__":
    unittest.main()
