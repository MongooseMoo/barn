import json
import tempfile
import unittest
from pathlib import Path

from fuzz_cross_engine import (CHUNK, CONVERTED, DIRECTIONS, TEST_PREFIX, TOAST_SELF, classify, converted_case,
                               engine_error, failed_programs, failing_step, failure_class, junit_results,
                               load_programs, omissions, only_known_981, render_report, suite, summary_line,
                               test_case, toast_did_not_boot, toast_self_retry)
from fuzz_report import divergence_classes, report

FIXTURES = Path(__file__).resolve().parent / "fixtures" / "fuzz"
# Real harness results (--junitxml) of scripts/fuzz_cross_engine.py on four
# one-layer seeds (choices 0000010000, 0000010101, 0000010200, 0000000000):
# Barn from before PR 886 writing, Toast resuming; and Toast writing, master
# Barn resuming, where the call_function("eval", ...) seed does not boot.
PRE886_BARN_FIRST = FIXTURES / "cross-engine" / "pre886-barn-first.xml"
MASTER_TOAST_FIRST = FIXTURES / "cross-engine" / "master-toast-first.xml"
# Real output of one local run on master (2026-11-21) over the two programs of
# the lane's findings 2 and 3 (choices 000010e38d53bab33300, recreate's hook;
# c9c9b1cfa79e9e9eff6dc9c9c9640090, call_function("create")) and the two
# programs of CORPUS: Barn writing, Toast not booting on two of them; the
# converted session on those two; and what the conversions printed.
MASTER_BARN_FIRST = FIXTURES / "cross-engine" / "master-barn-first.xml"
MASTER_CONVERTED = FIXTURES / "cross-engine" / "master-barn-first-toast-loadable.xml"
MASTER_CONVERSION_LOG = FIXTURES / "cross-engine" / "master-barn-first-toast-loadable-conversions.txt"
DID_NOT_BOOT = ["generated_f24a887c0db08fa9", "generated_b36735a4330d379f"]
# Nightly run 48941805156 (artifact fuzz-failure-ToastCrossEngineCheckpoint):
# the test cases, copied unchanged with the admission test, of three programs
# Barn and Toast each refused to boot on the other's checkpoint (#981):
# 00d2db2d306fcbb8 suspends in recycle()'s exitfunc, 017b6d3977ff463f in
# create's and recreate's initialize, 01af6e9f5df9c8da in create's
# initialize. Their chunks are 6, 11 and 14; the conversion log is chunk 11's.
RUN_981 = ["generated_00d2db2d306fcbb8", "generated_017b6d3977ff463f", "generated_01af6e9f5df9c8da"]
RUN_TOAST_FIRST = FIXTURES / "cross-engine" / "run48941805156-toast-first.xml"
RUN_BARN_FIRST = FIXTURES / "cross-engine" / "run48941805156-barn-first.xml"
RUN_CONVERTED = FIXTURES / "cross-engine" / "run48941805156-barn-first-toast-loadable.xml"
RUN_CONVERSION_LOG = FIXTURES / "cross-engine" / "run48941805156-barn-first-toast-loadable-011.txt"
# The same three programs as a toast-self session (stock WSL Toast 03af4fa,
# --server-command Toast and no restart command): 00d2db2d306fcbb8's resume
# panics Toast (step 6) and the next test, 017b6d3977ff463f, fails before it
# starts; 01af6e9f5df9c8da's result differs (step 7, from its own session).
# The retry is 017b6d3977ff463f alone (step 7).
RUN_TOAST_SELF = FIXTURES / "cross-engine" / "run48941805156-toast-self.xml"
RUN_TOAST_SELF_RETRY = FIXTURES / "cross-engine" / "run48941805156-toast-self-retry.xml"
# scripts/fuzz_cross_engine.py on the same three programs with Barn that drops
# a Toast create/recreate/recycle continuation at boot
# (fix/boot-drops-object-continuation): Barn boots and B's result differs
# (step 7); toast-self fails at step 6 (panic) or 7.
FIXED_TOAST_FIRST = FIXTURES / "cross-engine" / "rerun-fixed-toast-first.xml"
FIXED_TOAST_SELF = FIXTURES / "cross-engine" / "rerun-fixed-toast-self.xml"
# Byte-for-byte records from Go's fuzz cache for FuzzSuspendedStackCheckpoint;
# two of them render the same program.
CORPUS = FIXTURES / "FuzzSuspendedStackCheckpoint"

EVAL_PROGRAM = "\n".join([
    "o = create(#-1);",
    'add_property(#0, "suspended_stack", o, {o.owner, "r"});',
    "results = {};",
    'r1 = call_function("eval", "suspend(); v = 0; return {1, v};");',
    "if (!r1[1]) raise(E_INVARG, tostr(1), r1[2]); endif",
    "v = r1;",
    "results = {@results, v};",
    "return results;",
])


def program(name, source=EVAL_PROGRAM):
    return {"name": name, "origin": f"/corpus/{name}", "lane": "/corpus", "choices": "0000010200",
            "source": source}


class GeneratedTestTests(unittest.TestCase):
    def test_suite_is_json_yaml_with_one_restart_test_per_program(self):
        text = json.dumps(suite([program("generated_a"), program("generated_b")]))
        loaded = json.loads(text)
        self.assertEqual([test["name"] for test in loaded["tests"]], ["generated_a", "generated_b"])
        steps = loaded["tests"][0]["steps"]
        self.assertEqual([next(iter(step)) for step in steps],
                         ["run", "run", "run", "run", "restart_server", "run", "run"])
        # A toast-self session keeps its server across tests, so each test
        # removes its tasks and the two properties it installs.
        cleanup = loaded["tests"][0]["cleanup"][0]["run"]
        self.assertTrue(cleanup.startswith('"9 cleanup";'))
        self.assertIn('delete_property(#0, "cross_engine")', cleanup)
        self.assertIn('delete_property(#0, "suspended_stack")', cleanup)
        self.assertIn("kill_task", cleanup)
        # The checkpoint is waited for, so the restart reads this run's dump.
        self.assertEqual(steps[4]["restart_server"]["checkpoint_timeout_ms"], 10000)
        # Every code step starts with the number failure_class reads.
        self.assertEqual([step["run"].split(";", 1)[0] for step in steps if "run" in step],
                         ['"1 install"', '"2 run A"', '"3 start B"', '"4 checkpoint"', '"6 resume B"',
                          '"7 compare"'])
        self.assertEqual(loaded["tests"][0]["permission"], "wizard")

    def test_program_lines_are_installed_as_moo_string_literals(self):
        setup = test_case("generated_a", EVAL_PROGRAM)["steps"][0]["run"]
        # The quote and the backslash-free eval() source survive as one
        # literal per line, in order.
        self.assertIn('"r1 = call_function(\\"eval\\", \\"suspend(); v = 0; return {1, v};\\");"', setup)
        line = next(line for line in setup.split("\n") if 'set_verb_code(h, "run"' in line)
        self.assertEqual(line.count('", "') + 1, len(EVAL_PROGRAM.split("\n")))
        backslash = test_case("generated_a", 'x = "a\\\\b";')["steps"][0]["run"]
        self.assertIn('{"x = \\"a\\\\\\\\b\\";"}', backslash)


class ResultTests(unittest.TestCase):
    def test_pre886_export_divergence_is_classified_as_a_changed_result(self):
        results = junit_results(PRE886_BARN_FIRST)
        names = [program(name.split("::")[1].rstrip("]")) for name in results if TEST_PREFIX in name]
        rows, problems = classify(names, [("barn-first", names, results)])
        self.assertEqual(problems, [])
        kinds = {row["name"]: (row["kind"], row.get("class")) for row in rows}
        self.assertEqual(kinds["generated_8855508aade16ec5"], ("match", None))
        changed = ("divergence", "barn-first: the result differs after the restart")
        for name in ("generated_00d4713429e4fd21", "generated_8e0c5acc0a2f5318", "generated_3c477a14bb6f1b4e"):
            self.assertEqual(kinds[name], changed)
        eval_0 = next(row for row in rows if row["name"] == "generated_00d4713429e4fd21")
        self.assertEqual(summary_line(eval_0["message"]),
                         "expected value 1, but got ['no restart', [['return', [[1, [1, 0]]]], []], "
                         "'restarted', [['return', [[1, 0]]], []]]")

    def test_master_import_failure_is_classified_as_a_server_that_did_not_boot(self):
        results = junit_results(MASTER_TOAST_FIRST)
        names = [program(name.split("::")[1].rstrip("]")) for name in results if TEST_PREFIX in name]
        rows, problems = classify(names, [("toast-first", names, results)])
        self.assertEqual(problems, [])
        failed = [row for row in rows if row["kind"] == "divergence"]
        self.assertEqual([row["name"] for row in failed], ["generated_3c477a14bb6f1b4e"])
        self.assertEqual(failed[0]["class"], "toast-first: the other engine did not boot on the checkpoint: "
                         'level=ERROR msg="Barn failed" err="load database: restore suspended tasks: suspended task N: '
                         'native frame N: native builtin continuation requires conversion')
        line = summary_line(failed[0]["message"])
        self.assertTrue(line.startswith("moo_conformance.server.RestartCommandError: Managed server exited"), line)
        self.assertIn('level=ERROR msg="Barn failed" err="load database: restore suspended tasks: suspended task '
                      '963952496: native frame 3: native builtin continuation requires conversion"', line)

    def test_a_session_without_results_or_with_a_failed_admission_is_inconclusive(self):
        chunk = [program("generated_a")]
        rows, problems = classify(chunk, [("barn-first", chunk, None)])
        self.assertEqual([row["kind"] for row in rows], ["missing"])
        self.assertIn("barn-first: the harness wrote no results", problems)
        admission = {"test_capability_admission": {"outcome": "failed", "message": "probe failed"},
                     "test_yaml_conformance[x.yaml::generated_a]": {"outcome": "skipped", "message": "s"}}
        rows, problems = classify(chunk, [("toast-first", chunk, admission)])
        self.assertEqual([row["kind"] for row in rows], ["skipped"])
        self.assertIn("toast-first: harness test test_capability_admission failed: probe failed", problems)

    def test_failure_class_names_the_step_or_the_restart(self):
        self.assertEqual(failure_class("barn-first", "Test 'step '\"6 resume B\";\nreturn #0....'' expected"),
                         "barn-first: the restored tasks did not finish")
        self.assertEqual(failure_class("toast-first", "Test 'step '\"1 install\";\nh = cre...'' got"),
                         "toast-first: the program did not install")
        self.assertEqual(failure_class("barn-first", "something else"), "barn-first: the test failed")


def run_programs(names=RUN_981):
    return [program(name) for name in names]


def failed_result(step):
    return {"outcome": "failed", "message": f"Test 'step '\"{step} x\";\nreturn ...'' expected value 1"}


class EngineErrorTests(unittest.TestCase):
    def test_boot_failure_class_carries_the_failing_engines_normalised_error(self):
        toast = junit_results(RUN_BARN_FIRST)
        barn = junit_results(RUN_TOAST_FIRST)
        for name in RUN_981:
            toast_message = next(result["message"] for key, result in toast.items() if name in key)
            # Toast's last line is its generic "Cannot load database!".
            self.assertEqual(engine_error(toast_message), "*** READ_ACTIV: Bad PC for suspended task.")
            self.assertEqual(failure_class("barn-first", toast_message),
                             "barn-first: the other engine did not boot on the checkpoint: "
                             "*** READ_ACTIV: Bad PC for suspended task.")
            barn_message = next(result["message"] for key, result in barn.items() if name in key)
            self.assertEqual(engine_error(barn_message),
                             'level=ERROR msg="Barn failed" err="load database: restore suspended tasks: '
                             'suspended task N: native frame N: native builtin continuation requires conversion')
        # errors.Join's further tasks do not make another class.
        joined = barn_message.replace('requires conversion"\n', 'requires conversion\\nsuspended task 7: native frame 2: '
                                      'native builtin continuation requires conversion"\n')
        self.assertNotEqual(joined, barn_message)
        self.assertEqual(engine_error(joined), engine_error(barn_message))
        # A step that compared a value carries no server log.
        self.assertIsNone(engine_error(failed_result(7)["message"]))

    def test_a_toast_panic_fails_its_step_and_the_next_test_fails_before_any_step(self):
        results = junit_results(RUN_TOAST_SELF)
        panicked, victim = (next(result for name, result in results.items() if program in name)
                            for program in RUN_981[:2])
        self.assertTrue(panicked["message"].endswith("but got '*** Shutting down: server panic ***'"), panicked)
        self.assertEqual(failing_step(panicked["message"]), 6)
        self.assertTrue(victim["message"].startswith("moo_conformance.server.ManagedServerLifecycleError: Managed "
                                                     "server exited unexpectedly"), victim["message"][:200])
        self.assertIsNone(failing_step(victim["message"]))
        self.assertEqual(engine_error(victim["message"]), "*** PANIC: Can't happen in bf_recycle")


class OracleFailsTests(unittest.TestCase):
    def test_toast_first_boot_refusal_stays_a_divergence_where_toast_boots_its_own_checkpoint(self):
        programs = run_programs()
        rows, problems = classify(programs, [("toast-first", programs, junit_results(RUN_TOAST_FIRST)),
                                             (TOAST_SELF, programs, junit_results(RUN_TOAST_SELF)),
                                             (TOAST_SELF, run_programs(RUN_981[1:2]),
                                              junit_results(RUN_TOAST_SELF_RETRY))])
        self.assertEqual(problems, [])
        # Barn refused at the restart (step 5); Toast booted and failed later.
        self.assertEqual([(row["direction"], row["kind"]) for row in rows], [("toast-first", "divergence")] * 3)

    def test_toast_first_failure_is_oracle_fails_when_toast_fails_its_own_checkpoint_as_early(self):
        programs = run_programs()
        rows, problems = classify(programs, [("toast-first", programs, junit_results(FIXED_TOAST_FIRST)),
                                             (TOAST_SELF, programs, junit_results(FIXED_TOAST_SELF))])
        self.assertEqual(problems, [])
        self.assertEqual([row["kind"] for row in rows], ["oracle-fails"] * 3)
        self.assertEqual({failing_step(row["message"]) for row in rows}, {7})
        self.assertEqual(sorted(failing_step(row["oracle"]) for row in rows), [6, 7, 7])

    def test_toast_first_failure_stays_a_divergence_when_toast_passes_or_fails_later_or_before_the_restart(self):
        programs = run_programs()
        barn = junit_results(FIXED_TOAST_FIRST)
        names = [name for name in barn if TEST_PREFIX in name]
        for oracle in ({"outcome": "passed", "message": ""}, failed_result(8), failed_result(1),
                       {"outcome": "failed", "message": "no step named"}):
            rows, _ = classify(programs, [("toast-first", programs, barn),
                                          (TOAST_SELF, programs, {name: oracle for name in names})])
            self.assertEqual([row["kind"] for row in rows], ["divergence"] * 3, oracle)
            self.assertTrue(all(row["class"] == "toast-first: the result differs after the restart" for row in rows))
        # No toast-self session at all.
        rows, _ = classify(programs, [("toast-first", programs, barn)])
        self.assertEqual([row["kind"] for row in rows], ["divergence"] * 3)

    def test_a_toast_self_test_that_failed_before_it_started_is_retried_and_the_retry_counts(self):
        programs = run_programs()
        first = junit_results(RUN_TOAST_SELF)
        self.assertEqual([row["name"] for row in failed_programs(programs, junit_results(FIXED_TOAST_FIRST))], RUN_981)
        retry = toast_self_retry(programs, first)
        self.assertEqual([row["name"] for row in retry], [RUN_981[1]])
        self.assertEqual(toast_self_retry(retry, junit_results(RUN_TOAST_SELF_RETRY)), [])
        barn = ("toast-first", programs, junit_results(FIXED_TOAST_FIRST))
        rows, _ = classify(programs, [barn, (TOAST_SELF, programs, first)])
        self.assertEqual([row["kind"] for row in rows], ["oracle-fails", "divergence", "oracle-fails"])
        rows, problems = classify(programs, [barn, (TOAST_SELF, programs, first),
                                             (TOAST_SELF, retry, junit_results(RUN_TOAST_SELF_RETRY))])
        self.assertEqual(problems, [])
        self.assertEqual([row["kind"] for row in rows], ["oracle-fails"] * 3)

    def test_toast_self_tests_the_harness_did_not_run_after_a_lifecycle_failure_are_retried(self):
        # After the managed lifecycle failure the harness runs no more of the
        # session's tests (moo-conformance plugin.py
        # _record_managed_lifecycle_failure), so a program after the victim
        # has no result at all (run 49245381026: 176 such programs, "missing").
        programs = run_programs()
        stopped = {name: result for name, result in junit_results(RUN_TOAST_SELF).items()
                   if RUN_981[2] not in name}
        retry = toast_self_retry(programs, stopped)
        self.assertEqual([row["name"] for row in retry], RUN_981[1:])
        rows, problems = classify(programs, [("toast-first", programs, junit_results(FIXED_TOAST_FIRST)),
                                             (TOAST_SELF, programs, stopped),
                                             (TOAST_SELF, retry, junit_results(FIXED_TOAST_SELF))])
        self.assertEqual(problems, [])
        self.assertEqual([row["kind"] for row in rows], ["oracle-fails"] * 3)


class ConvertedTests(unittest.TestCase):
    def test_barn_first_boot_failure_is_converted_only_when_its_chunk_left_out_tasks_only_for_981(self):
        programs = run_programs()
        sessions = [("barn-first", programs, junit_results(RUN_BARN_FIRST)),
                    (CONVERTED, programs, junit_results(RUN_CONVERTED))]
        logged = omissions(RUN_CONVERSION_LOG.read_text(encoding="utf-8"))
        self.assertEqual(logged["omitted"], 12)
        self.assertTrue(only_known_981(logged))
        rows, problems = classify(programs, sessions, set(RUN_981))
        self.assertEqual(problems, [])
        self.assertEqual([(row["direction"], row["kind"]) for row in rows],
                         [("barn-first", "converted")] * 3 + [(CONVERTED, "match")] * 3)
        # One task left out for another reason keeps the chunk's failures.
        other = RUN_CONVERSION_LOG.read_text(encoding="utf-8") + (
            "omitted task 9: #-1:, this #-1: frame 2 (#16:go): move continuation has no Toast form\n")
        self.assertFalse(only_known_981(omissions(other)))
        self.assertFalse(only_known_981(omissions("")))
        rows, _ = classify(programs, sessions)
        self.assertEqual([row["kind"] for row in rows if row["direction"] == "barn-first"], ["divergence"] * 3)
        # A converted copy that did not boot keeps the failure too.
        failed = {name: {"outcome": "failed", "message": "RestartCommandError"} for name in junit_results(RUN_CONVERTED)
                  if TEST_PREFIX in name}
        rows, _ = classify(programs, [sessions[0], (CONVERTED, programs, failed)], set(RUN_981))
        self.assertEqual([row["kind"] for row in rows if row["direction"] == "barn-first"], ["divergence"] * 3)

    def test_excused_failures_have_their_own_sections_and_are_not_filed(self):
        programs = run_programs()
        rows, problems = classify(programs, [("barn-first", programs, junit_results(RUN_BARN_FIRST)),
                                             (CONVERTED, programs, junit_results(RUN_CONVERTED)),
                                             ("toast-first", programs, junit_results(FIXED_TOAST_FIRST)),
                                             (TOAST_SELF, programs, junit_results(FIXED_TOAST_SELF))], set(RUN_981))
        counts = {}
        for row in rows:
            counts[row["kind"]] = counts.get(row["kind"], 0) + 1
        self.assertEqual(counts, {"converted": 3, "match": 3, "oracle-fails": 3})
        summary = {"outcome": "success", "programs": 3, "counts": counts, "problems": problems, "lanes": {},
                   "toast": "toaststunt/build/moo", "toast_sha256": "t", "barn": "bin/barn", "barn_sha256": "b"}
        text = render_report(summary, rows)
        self.assertIn("## oracle fails (3)\n", text)
        self.assertIn("## converted (3)\n", text)
        self.assertIn(f"- {DIRECTIONS[TOAST_SELF]}: expected value 1, but got '*** Shutting down: server panic ***'", text)
        self.assertNotIn("## divergence", text)
        self.assertNotIn("- signature:", text)
        self.assertEqual(divergence_classes(text), (None, []))


    def test_converted_case_runs_up_to_the_restart_then_checks_the_world(self):
        full = test_case("generated_a", EVAL_PROGRAM)["steps"]
        steps = converted_case("generated_a", EVAL_PROGRAM)["steps"]
        self.assertEqual(steps[:5], full[:5])
        self.assertIn("restart_server", steps[4])
        self.assertEqual(len(steps), 6)
        self.assertTrue(steps[5]["run"].startswith('"8 converted copy";'))
        self.assertEqual(steps[5]["expect"], {"value": 1})
        loaded = json.loads(json.dumps(suite([program("generated_a")], converted_case)))
        self.assertEqual([next(iter(step)) for step in loaded["tests"][0]["steps"]],
                         ["run", "run", "run", "run", "restart_server", "run"])

    def test_only_programs_toast_did_not_boot_on_are_converted(self):
        results = junit_results(MASTER_BARN_FIRST)
        names = [program(name.split("::")[1].rstrip("]")) for name in results if TEST_PREFIX in name]
        self.assertEqual(len(names), 4)
        stuck = toast_did_not_boot(names, results)
        self.assertEqual(sorted(row["name"] for row in stuck), sorted(DID_NOT_BOOT))
        self.assertEqual(toast_did_not_boot(names, None), [])

    def test_conversion_log_counts_each_omitted_task_by_reason(self):
        logged = omissions(MASTER_CONVERSION_LOG.read_text(encoding="utf-8"))
        # The admission test's restart converts too, with nothing to omit.
        self.assertEqual(logged["conversions"], 3)
        self.assertEqual(logged["omitted"], 2)
        reason = "stock Toast does not resume a create, recreate or recycle continuation from its checkpoint"
        self.assertEqual(logged["reasons"], {f"call_function: {reason}": 1, f"recreate: {reason}": 1})
        self.assertEqual(omissions(""), {"conversions": 0, "omitted": 0, "reasons": {}})

    def test_converted_copies_that_boot_match_and_one_that_does_not_is_a_divergence(self):
        results = junit_results(MASTER_CONVERTED)
        stuck = [program(name) for name in DID_NOT_BOOT]
        rows, problems = classify(stuck, [(CONVERTED, stuck, results)])
        self.assertEqual(problems, [])
        self.assertEqual([row["kind"] for row in rows], ["match", "match"])
        self.assertEqual(failure_class(CONVERTED, "moo_conformance.server.RestartCommandError: Managed server exited"),
                         "barn-first-toast-loadable: the other engine did not boot on the checkpoint")
        self.assertEqual(failure_class(CONVERTED, "Test 'step '\"8 converted copy\";\nreturn ...'' expected"),
                         "barn-first-toast-loadable: Toast did not answer on the converted copy")

    def test_report_counts_omitted_tasks_and_the_reporter_still_files_the_first_divergence(self):
        results = junit_results(MASTER_BARN_FIRST)
        names = [program(name.split("::")[1].rstrip("]")) for name in results if TEST_PREFIX in name]
        stuck = toast_did_not_boot(names, results)
        rows, problems = classify(names, [("barn-first", names, results),
                                          (CONVERTED, stuck, junit_results(MASTER_CONVERTED))])
        logged = omissions(MASTER_CONVERSION_LOG.read_text(encoding="utf-8"))
        summary = {"outcome": "divergence", "programs": 4, "counts": {"match": 4, "divergence": 2},
                   "problems": problems, "lanes": {}, "toast": "toaststunt/build/moo", "toast_sha256": "t",
                   "barn": "bin/barn", "barn_sha256": "b", "converted": {"programs": len(stuck), **logged}}
        text = render_report(summary, rows)
        self.assertIn("## converted copies\n\n- programs whose Barn checkpoint Toast did not boot on: 2\n"
                      "- conversions: 3; tasks omitted: 2\n- omitted 1: call_function: ", text)
        self.assertIn("- omitted 1: recreate: ", text)
        result = report("go version go1.27.1 linux/amd64\n" + text, "./scripts", "ToastCrossEngineCheckpoint",
                        "commit")[0]
        self.assertEqual(result["kind"], "divergence")
        self.assertIn(result["input_path"], DID_NOT_BOOT)
        self.assertIn(f"- {DIRECTIONS['barn-first']}: moo_conformance.server.RestartCommandError",
                      result["first_error"])


class ReportTests(unittest.TestCase):
    def test_report_is_a_divergence_the_reporter_files_under_its_class(self):
        results = junit_results(MASTER_TOAST_FIRST)
        names = [program(name.split("::")[1].rstrip("]")) for name in results if TEST_PREFIX in name]
        rows, problems = classify(names, [("toast-first", names, results)])
        summary = {"outcome": "divergence", "programs": 4, "counts": {"match": 3, "divergence": 1},
                   "problems": problems, "lanes": {}, "toast": "toaststunt/build/moo", "toast_sha256": "t",
                   "barn": "bin/barn", "barn_sha256": "b"}
        text = render_report(summary, rows)
        result = report("go version go1.27.1 linux/amd64\n" + text, "./scripts", "ToastCrossEngineCheckpoint",
                        "commit")[0]
        self.assertEqual(result["kind"], "divergence")
        self.assertEqual(result["input_path"], "generated_3c477a14bb6f1b4e")
        self.assertEqual(result["input_text"], EVAL_PROGRAM)
        first = result["first_error"].split("\n")
        self.assertEqual(first[0], "## divergence (1)")
        self.assertTrue(first[1].startswith(f"- {DIRECTIONS['toast-first']}: moo_conformance.server."
                                            "RestartCommandError"), first[1])
        self.assertEqual(first[2], "- test: `generated_3c477a14bb6f1b4e` in `toast-first`")
        self.assertEqual(first[3], "- toast binary: `toaststunt/build/moo` sha256 `t`")
        # The signature is the failure class, so another input with the same
        # failure in a later cycle is the same issue.
        other = report("go version go1.27.1 linux/amd64\n" + text.replace("generated_3c477a14bb6f1b4e", "generated_x"),
                       "./scripts", "ToastCrossEngineCheckpoint", "commit")[0]
        self.assertEqual(other["signature"], result["signature"])
        changed = report("go version go1.27.1 linux/amd64\n" + text.replace(
            "signature: toast-first: the other engine did not boot",
            "signature: toast-first: the restored tasks did not finish"), "./scripts", "ToastCrossEngineCheckpoint",
            "commit")[0]
        self.assertNotEqual(changed["signature"], result["signature"])


class CorpusTests(unittest.TestCase):
    def test_corpus_records_render_once_per_distinct_program(self):
        with tempfile.TemporaryDirectory() as directory:
            missing = Path(directory) / "missing"
            programs, lanes = load_programs([CORPUS, missing])
        self.assertEqual(lanes[str(CORPUS)], {"records": 3, "duplicates": 1, "programs": 2, "undecodable": []})
        self.assertEqual(lanes[str(missing)]["records"], 0)
        self.assertEqual(len(programs), 2)
        for record in programs:
            self.assertTrue(record["name"].startswith(TEST_PREFIX))
            self.assertIn("suspend()", record["source"])
            self.assertTrue(record["source"].endswith("return results;"))
        self.assertGreater(CHUNK, 0)


if __name__ == "__main__":
    unittest.main()
