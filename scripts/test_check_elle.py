import lzma
import re
import tempfile
import types
import unittest
from pathlib import Path
from unittest.mock import patch

import check_elle
from check_elle import CASES, FAULTS, lifecycle_verdict, select_cases, verdict


class FaultListTests(unittest.TestCase):
    def test_driver_runs_every_fault_the_workload_knows(self):
        source = (Path(__file__).resolve().parent.parent / "engine" /
                  "elle_workload_test.go").read_text(encoding="utf-8")
        declared = re.search(r"^var elleFaults = \[\]string\{([^}]*)\}", source, re.MULTILINE)
        self.assertIsNotNone(declared)
        self.assertEqual(re.findall(r'"([^"]+)"', declared.group(1)), FAULTS)


class CaseSelectionTests(unittest.TestCase):
    def test_default_selects_every_case_in_the_historical_order(self):
        self.assertEqual(select_cases(None), CASES)
        self.assertEqual(CASES[:6], ["checkpoint-drop-append", "lifecycle-healthy",
                                     "lifecycle-finished-task-index", "held",
                                     "fault-hot-map-carry-after-prune", "seeds"])
        self.assertEqual(CASES[6:8], ["checkpoint-owned-capture", "fault-checkpoint-live-reads"])
        self.assertEqual(CASES[8:], [f"fault-{fault}" for fault in FAULTS])

    def test_subset_keeps_the_canonical_order(self):
        self.assertEqual(select_cases(["fault-verb-memo", "seeds", "held"]),
                         ["held", "seeds", "fault-verb-memo"])

    def test_rejects_unknown_and_repeated_labels(self):
        for labels in (["seed-412"], ["fault-nope"], ["held", "held"], []):
            with self.assertRaises(ValueError):
                select_cases(labels)


class HistoryRetentionTests(unittest.TestCase):
    def retained(self, fault, accepted):
        """The history files one case leaves behind, by name."""
        with tempfile.TemporaryDirectory() as directory:
            output = Path(directory)

            def workload(command, log, env):
                case = Path(env["BARN_ELLE_OUTPUT"])
                case.mkdir()
                for model in ("list-append", "rw-register"):
                    (case / f"{model}.edn").write_bytes(model.encode() * 1000)
                return 0, ""

            def checker(java, jar, history, case, record):
                return record, [] if accepted else ["rejected"]

            with patch.object(check_elle, "run", workload), \
                    patch.object(check_elle, "check_history", checker), \
                    patch.object(check_elle, "test_process_findings", lambda path: []):
                check_elle.check_isolation_cases(
                    types.SimpleNamespace(output=output, rounds=1, java="", jar=""), [("case", 1, fault)])
            return {path.name: lzma.decompress(path.read_bytes()) if path.suffix == ".xz" else path.read_bytes()
                    for path in (output / "case").iterdir()}

    def test_only_accepted_healthy_histories_are_compressed(self):
        raw = {f"{model}.edn": model.encode() * 1000 for model in ("list-append", "rw-register")}
        self.assertEqual(self.retained("", True), {name + ".xz": body for name, body in raw.items()})
        self.assertEqual(self.retained("", False), raw)
        self.assertEqual(self.retained("verb-memo", True), raw)


class WorkflowShardTests(unittest.TestCase):
    def test_elle_matrix_runs_every_case_exactly_once(self):
        workflow = (Path(__file__).resolve().parent.parent / ".github" / "workflows" /
                    "elle.yml").read_text(encoding="utf-8")
        shards = re.findall(r"^\s+cases: '([^']*)'$", workflow, re.MULTILINE)
        self.assertGreater(len(shards), 1)
        labels = [label for shard in shards for label in shard.split()]
        self.assertEqual(sorted(labels), sorted(CASES))


class LifecycleVerdictTests(unittest.TestCase):
    def test_requires_the_specific_completed_failure(self):
        witness = "parent observed {194, 0}, want {194, 1}; dispatched while handler held=1\n"
        completed = ("--- FAIL: TestUncaughtHandlerBeforeYieldedParent (0.01s)\n"
                     "FAIL\tgithub.com/MongooseMoo/barn/engine\t0.01s\n")
        output = witness + completed
        self.assertEqual(lifecycle_verdict(1, output, "finished-task-index"), "rejected")
        for code, invalid in ((0, output), (2, output), (1, completed),
                              (1, witness), (1, output.replace("--- FAIL:", "--- PASS:")),
                              (1, output.replace("FAIL\tgithub.com", "panic:\tgithub.com"))):
            with self.assertRaises(ValueError):
                lifecycle_verdict(code, invalid, "finished-task-index")

    def test_healthy_requires_the_test_to_run_and_finish(self):
        output = ("--- PASS: TestUncaughtHandlerBeforeYieldedParent (0.01s)\n"
                  "ok\tgithub.com/MongooseMoo/barn/engine\t0.01s\n")
        self.assertEqual(lifecycle_verdict(0, output, ""), "passed")
        for invalid in ("", output.replace("PASS:", "SKIP:"), "ok [no tests to run]\n"):
            with self.assertRaises(ValueError):
                lifecycle_verdict(0, invalid, "")


class VerdictTests(unittest.TestCase):
    def test_explicit_verdicts(self):
        history = Path("/tmp/evidence/list-append.edn")
        for value in ("true", "false", "unknown"):
            self.assertEqual(verdict(f"INFO ignored\n{history} \t {value}\n", history), value)

    def test_does_not_accept_unrelated_true(self):
        history = Path("/tmp/evidence/list-append.edn")
        for output in ("true", "/other.edn true\n", f"ERROR {history} true\n",
                       f"{history} true\n{history} false\n", f"{history} maybe\n"):
            with self.assertRaises(ValueError):
                verdict(output, history)


if __name__ == "__main__":
    unittest.main()
