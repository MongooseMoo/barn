from importlib.util import find_spec
from pathlib import Path
import sys
import tempfile
import unittest
import xml.etree.ElementTree as ET

sys.path.insert(0, str(Path(__file__).resolve().parent))
from conformance_shards import (ADMISSION, capability_names, check, check_execution, collected_ids, junit_ids,  # noqa: E402
                                merge, select_args, shard_files, units)

CONF = "moo-conformance-tests.src.moo_conformance.test_conformance"
CPU = "moo-conformance-tests.src.moo_conformance.test_task_cpu_seconds"


def yaml_id(case):
    return (CONF, f"test_yaml_conformance[{case}]")


class CapabilityTests(unittest.TestCase):
    def test_suite_and_test_level_names_are_collected(self):
        doc = {"provides": "queued_tasks", "assumes": "fork",
               "tests": [{"name": "a", "provides": "sqlite"}, {"name": "b", "assumes": ["sqlite", "x"]}]}
        self.assertEqual(capability_names(doc), {"queued_tasks", "fork", "sqlite", "x"})

    def test_a_suite_without_capabilities_has_none(self):
        self.assertEqual(capability_names({"tests": [{"name": "a"}]}), set())
        self.assertEqual(capability_names(None), set())


class UnitTests(unittest.TestCase):
    def test_files_sharing_a_capability_form_one_unit(self):
        # capabilities/queued_tasks.yaml provides what fork/*.yaml assume; the
        # capability manager is per session, so they must share a shard.
        docs = {
            "basic/a.yaml": {},
            "capabilities/queued_tasks.yaml": {"provides": "queued_tasks"},
            "fork/fork_observation.yaml": {"assumes": ["queued_tasks"]},
            "fork/fork_timing.yaml": {"assumes": ["queued_tasks"]},
            "server/z.yaml": {},
        }
        self.assertEqual(units(docs), [
            ["basic/a.yaml"],
            ["capabilities/queued_tasks.yaml", "fork/fork_observation.yaml", "fork/fork_timing.yaml"],
            ["server/z.yaml"],
        ])

    def test_capabilities_join_transitively(self):
        docs = {"a.yaml": {"provides": "p"}, "b.yaml": {"assumes": ["p", "q"]}, "c.yaml": {"provides": "q"}}
        self.assertEqual(units(docs), [["a.yaml", "b.yaml", "c.yaml"]])


class ShardTests(unittest.TestCase):
    docs = {f"server/{i:02d}.yaml": {} for i in range(10)}

    def test_every_file_lands_in_exactly_one_shard(self):
        shards = [shard_files(self.docs, k, 3) for k in (1, 2, 3)]
        flat = [f for files in shards for f in files]
        self.assertEqual(sorted(flat), sorted(self.docs))
        self.assertEqual(len(flat), len(set(flat)))

    def test_units_are_dealt_in_path_order(self):
        self.assertEqual(shard_files(self.docs, 2, 3), ["server/01.yaml", "server/04.yaml", "server/07.yaml"])

    def test_server_quota_suite_has_a_separate_session(self):
        docs = {**self.docs, "server/limits.yaml": {"teardown": {"code": "load_server_options();"}}}
        shards = [shard_files(docs, k, 4) for k in (1, 2, 3, 4)]
        self.assertEqual(shards[:3], [shard_files(self.docs, k, 3) for k in (1, 2, 3)])
        self.assertEqual(shards[3], ["server/limits.yaml"])

    def test_each_top_directory_is_dealt_from_the_first_shard(self):
        # Every directory spreads evenly, so the slow server/ and audit/ files
        # are not left to wherever the previous directory's count ended.
        docs = {"audit/a.yaml": {}, "audit/b.yaml": {}, "server/a.yaml": {}, "server/b.yaml": {}}
        self.assertEqual(shard_files(docs, 1, 3), ["audit/a.yaml", "server/a.yaml"])
        self.assertEqual(shard_files(docs, 2, 3), ["audit/b.yaml", "server/b.yaml"])
        self.assertEqual(shard_files(docs, 3, 3), [])

    def test_a_shard_outside_the_count_is_refused(self):
        for shard in (0, 4):
            with self.subTest(shard=shard), self.assertRaises(ValueError):
                shard_files(self.docs, shard, 3)

    def test_first_shard_keeps_the_other_test_modules(self):
        files = ["server/a.yaml", "vm/b.yaml"]
        self.assertEqual(select_args(files, 1, ["test_task_cpu_seconds"]), ["_tests/server/a.yaml", "_tests/vm/b.yaml"])

    def test_later_shards_deselect_the_other_test_modules(self):
        self.assertEqual(select_args(["server/a.yaml"], 2, ["test_a", "test_b"]),
                         ["_tests/server/a.yaml", "-k", "not test_a and not test_b"])

    def test_an_empty_shard_is_refused(self):
        # With no selector the CLI would run the whole suite in that shard.
        with self.assertRaises(ValueError):
            select_args([], 2, [])


class CollectTests(unittest.TestCase):
    def test_collect_only_lines_become_junit_ids(self):
        text = "\n".join([
            "moo-conformance-tests/src/moo_conformance/test_conformance.py::test_capability_admission",
            "moo-conformance-tests/src/moo_conformance/test_conformance.py::test_yaml_conformance[fork/f.yaml::a::b]",
            "moo-conformance-tests/src/moo_conformance/test_task_cpu_seconds.py::test_task_seconds_reset_on_resume",
            "",
            "14657 tests collected in 18.91s",
        ])
        self.assertEqual(collected_ids(text), [
            (CONF, ADMISSION), yaml_id("fork/f.yaml::a::b"), (CPU, "test_task_seconds_reset_on_resume")])


class CheckTests(unittest.TestCase):
    collected = [(CONF, ADMISSION), yaml_id("a.yaml::1"), yaml_id("b.yaml::2"), (CPU, "test_cpu")]

    def test_shards_that_partition_the_collection_pass(self):
        shards = {"1": [(CONF, ADMISSION), yaml_id("a.yaml::1"), (CPU, "test_cpu")],
                  "2": [(CONF, ADMISSION), yaml_id("b.yaml::2")]}
        problems, summary = check(self.collected, shards)
        self.assertEqual(problems, [])
        self.assertIn("5 shard testcases = 4 collected + 1 repeated admission", summary)

    def test_a_dropped_test_is_named(self):
        shards = {"1": [(CONF, ADMISSION), yaml_id("a.yaml::1"), (CPU, "test_cpu")], "2": [(CONF, ADMISSION)]}
        problems, _ = check(self.collected, shards)
        self.assertIn(f"collected but in no shard: {yaml_id('b.yaml::2')}", problems)

    def test_a_test_in_two_shards_is_named(self):
        shards = {"1": [(CONF, ADMISSION), yaml_id("a.yaml::1"), (CPU, "test_cpu")],
                  "2": [(CONF, ADMISSION), yaml_id("b.yaml::2"), (CPU, "test_cpu")]}
        problems, _ = check(self.collected, shards)
        self.assertIn(f"in shards 1, 2: {(CPU, 'test_cpu')}", problems)

    def test_a_shard_without_admission_is_named(self):
        shards = {"1": [(CONF, ADMISSION), yaml_id("a.yaml::1"), (CPU, "test_cpu")], "2": [yaml_id("b.yaml::2")]}
        problems, _ = check(self.collected, shards)
        self.assertIn("shard 2 did not run the capability admission test", problems)

    def test_a_test_never_collected_is_named(self):
        shards = {"1": [(CONF, ADMISSION), yaml_id("a.yaml::1"), yaml_id("b.yaml::2"), (CPU, "test_cpu"),
                        yaml_id("new.yaml::x")]}
        problems, _ = check(self.collected, shards)
        self.assertIn(f"in a shard but not collected: {yaml_id('new.yaml::x')}", problems)

    def test_no_shards_is_a_problem(self):
        problems, _ = check(self.collected, {})
        self.assertIn("no shard reports", problems)


class MergeTests(unittest.TestCase):
    def test_merge_keeps_every_testcase_under_one_testsuites(self):
        with tempfile.TemporaryDirectory() as tmp:
            one, two = Path(tmp, "1.xml"), Path(tmp, "2.xml")
            one.write_text('<testsuites><testsuite name="pytest" tests="2"><testcase classname="c" name="a" time="1"/>'
                           '<testcase classname="c" name="b" time="2"/></testsuite></testsuites>')
            two.write_text('<testsuite name="pytest" tests="1"><testcase classname="c" name="d" time="3"/></testsuite>')
            root = merge([one, two])
            self.assertEqual(root.tag, "testsuites")
            self.assertEqual(len(root.findall("testsuite")), 2)
            out = Path(tmp, "merged.xml")
            ET.ElementTree(root).write(out)
            self.assertEqual(junit_ids(out), [("c", "a"), ("c", "b"), ("c", "d")])


@unittest.skipUnless(find_spec("moo_conformance"), "requires the pinned conformance environment")
class ExecutionTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.suite = self.root / "tests"
        self.suite.mkdir()
        (self.suite / "coverage.yaml").write_text(
            '''name: coverage
tests:
  - name: outbound_off
    skip_if: option.OUTBOUND_NETWORK
    code: '1'
    expect: {value: 1}
  - name: needs_32_bit
    skip_if: feature.64bit
    code: '1'
    expect: {value: 1}
  - name: ordinary
    code: '1'
    expect: {value: 1}
''', encoding="utf-8")

    def report(self, file, **cases):
        suite = ET.Element("testsuite")
        for case, skip in cases.items():
            testcase = ET.SubElement(suite, "testcase", name=f"test_yaml_conformance[coverage.yaml::{case}]")
            if skip:
                ET.SubElement(testcase, "skipped", message=skip)
        path = self.root / file
        ET.ElementTree(suite).write(path, encoding="utf-8")
        return path

    def test_a_case_can_pass_on_a_supplemental_profile(self):
        default = self.report("default.xml", outbound_off="Incompatible with option: OUTBOUND_NETWORK",
                              needs_32_bit="Incompatible with feature: 64bit", ordinary=None)
        supplemental = self.report("off.xml", outbound_off=None)
        self.assertEqual(check_execution(default, supplemental, self.suite), (2, 1))

    def test_a_misspelled_requirement_cannot_hide_a_case(self):
        from moo_conformance.execution_ledger import ExecutionLedgerError

        path = self.suite / "coverage.yaml"
        path.write_text(path.read_text(encoding="utf-8").replace(
            "  - name: ordinary\n", "  - name: ordinary\n    requires: {builtins: [lenght]}\n"
        ), encoding="utf-8")
        default = self.report("default.xml", outbound_off="Incompatible with option: OUTBOUND_NETWORK",
                              needs_32_bit="Incompatible with feature: 64bit", ordinary="Requires builtin: lenght")
        supplemental = self.report("off.xml", outbound_off=None)
        with self.assertRaisesRegex(ExecutionLedgerError, "never executed by any profile: coverage.yaml::ordinary"):
            check_execution(default, supplemental, self.suite)

    def test_an_architecture_message_requires_a_declared_architecture_condition(self):
        from moo_conformance.execution_ledger import ExecutionLedgerError

        default = self.report("default.xml", outbound_off="Incompatible with option: OUTBOUND_NETWORK",
                              needs_32_bit="Incompatible with feature: 64bit",
                              ordinary="Incompatible with feature: 64bit")
        supplemental = self.report("off.xml", outbound_off=None)
        with self.assertRaisesRegex(ExecutionLedgerError, "never executed by any profile: coverage.yaml::ordinary"):
            check_execution(default, supplemental, self.suite)


if __name__ == "__main__":
    unittest.main()
