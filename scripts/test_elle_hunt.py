"""The Elle hunt's reading of failed runs, and its report."""

import json
from pathlib import Path
import tempfile
import unittest

import elle_hunt
from fuzz_report import report
from test_race_hunt import BLOCK, RACED, RULE

SEED_LINE = '    elle_workload_test.go:345: Elle seed=7 rounds=40 settings=map[] fault=""\n'
HEADER = "=== RUN   TestElleIsolationHistories\n" + SEED_LINE
FAILED = "--- FAIL: TestElleIsolationHistories (1.00s)\n"
CHECK = "    elle_workload_test.go:736: task 9 native error E_MAXREC stack=[]\n"


def accepted(model):
    return {"model": model, "verdict": "true", "exit_code": 0}


class SeedTests(unittest.TestCase):
    def findings(self, results, errors, log="", graphs=()):
        with tempfile.TemporaryDirectory() as directory:
            output = Path(directory)
            (output / "results.json").write_text(json.dumps({"results": results, "errors": errors}))
            (output / "seed-7-go.log").write_text(log)
            for graph in graphs:
                (output / "seed-7" / graph).parent.mkdir(parents=True, exist_ok=True)
                (output / "seed-7" / graph).write_text("cycle")
            return elle_hunt.seed_findings(output, 7)

    def test_a_rejected_history_names_its_anomalies(self):
        rejected = {"model": "list-append", "verdict": "false", "exit_code": 1}
        [text] = self.findings([rejected, accepted("rw-register")], ["seed-7/list-append: exit=1"],
                               graphs=["graphs-list-append/x/G-single.txt", "graphs-list-append/G1c.txt"])
        self.assertEqual(text, "isolation anomaly: list-append: G-single, G1c\n")
        [found] = report("go version x\nreproduce: again\n" + text, "./scripts", "ElleHunt", "commit")
        self.assertEqual((found["kind"], found["repro"]), ("isolation anomaly", "again"))
        [other] = report(text.replace("G1c", "G0"), "./scripts", "ElleHunt", "commit")
        self.assertNotEqual(found["signature"], other["signature"])

    def test_a_missing_verdict_is_not_an_anomaly(self):
        [text] = self.findings([{"model": "list-append", "exit_code": 1}], ["seed-7/list-append: expected one verdict"])
        self.assertEqual(report(text, "./scripts", "ElleHunt", "commit")[0]["kind"], "infrastructure")

    def test_a_failed_workload_reports_its_message_and_not_the_cut_history(self):
        missing = {"model": "rw-register"}
        [text] = self.findings([accepted("list-append"), missing], ["seed-7: Go workload exited 1"],
                               HEADER + CHECK + FAILED + "FAIL\n")
        self.assertIn(CHECK, text)
        [found] = report(text, "./scripts", "ElleHunt", "commit")
        self.assertEqual((found["kind"], found["first_error"]), ("failed check", CHECK.strip()))

    def test_a_race_does_not_hide_a_rejected_history(self):
        rejected = {"model": "list-append", "verdict": "false", "exit_code": 1}
        log = HEADER + RULE + BLOCK + RULE + RACED.replace("TestRaced", "TestElleIsolationHistories") + "FAIL\n"
        race, anomaly = self.findings([rejected], ["seed-7: Go workload exited 1"], log)
        self.assertEqual(race, BLOCK)
        self.assertEqual(anomaly, "isolation anomaly: list-append: no witness\n")

    def test_leaked_goroutines_are_a_finding(self):
        [text] = self.findings([accepted("list-append")], ["seed-7: a/end: 2 native goroutine leaks"])
        self.assertEqual(text, "error: seed-7: a/end: 2 native goroutine leaks")


class PlanTests(unittest.TestCase):
    def test_seeds_are_new_and_half_use_the_race_detector(self):
        with tempfile.TemporaryDirectory() as directory:
            args = type("Args", (), {"minutes": 1, "seed": 100, "out": Path(directory), "logs": Path(directory)})
            hunt = elle_hunt.Hunt(args, "go version x")
            plans = [hunt.plan() for _ in range(6)]
            hunt.deadline = 0
            self.assertIsNone(hunt.plan())
        self.assertEqual([plan[0] for plan in plans], [101, 102, 103, 104, 105, 106])
        self.assertEqual(sum(race for _, _, race in plans), 3)
        self.assertTrue(all(rounds in (elle_hunt.RACE_ROUNDS if race else elle_hunt.ROUNDS)
                            for _, rounds, race in plans))


if __name__ == "__main__":
    unittest.main()
