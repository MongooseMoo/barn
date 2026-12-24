"""Real nightly logs, issue reporting, and the workflow's own campaign step."""

import base64
import hashlib
import http.server
from io import BytesIO
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import textwrap
import threading
import unittest
import urllib.error
from unittest.mock import MagicMock, mock_open, patch

from fuzz_report import (DEFERRED, INLINE_LIMIT, RECORD_LIMIT, REPAIR_DISPATCH, TAIL_LIMIT, github_api,
                         issue_body, publish, report,
                         summarize)


ROOT = Path(__file__).resolve().parents[1]
FIXTURES = Path(__file__).with_name("fixtures") / "fuzz"
# Failing inputs named by the real logs, kept here because their target's
# input format has since changed. Their paths hold no testdata/fuzz, so
# scripts/fuzz_red_green.py does not take them for fuzz inputs.
CORPUS = FIXTURES / "corpus"
TARGET = "FuzzRestoreVMSnapshotDoesNotPanic"

# Exact summary lines produced by the differential count-mismatch regression,
# using its existing real Barn `Error: internal error: boom` transcript record.
UNATTRIBUTED_DIFFERENTIAL_PANIC = '''# Barn vs Toast fuzz differential

- outcome: divergence; partial coverage: True
- programs loaded: 1; eligible: 1; completed comparisons: 0
- results: {}
- record errors: ["barn: 3 result records for 2 inputs; see barn_raw.txt"]
- recovered Barn panics: ["Error: internal error: boom"]
'''


class FuzzReportTests(unittest.TestCase):
    def test_raw_fixtures_are_not_tool_truncations(self):
        for fixture in FIXTURES.rglob("*.log"):
            text = fixture.read_text()
            self.assertNotIn("Warning: truncated output", text, str(fixture))
            if fixture.parent == FIXTURES / "native":
                self.assertTrue(text.startswith("go version go"), str(fixture))
                self.assertIn("\nfuzz: elapsed:", text, str(fixture))
            else:
                self.assertEqual(fixture.parent, FIXTURES)
                self.assertTrue(text.startswith("Fuzz"), str(fixture))

    def real_report(self, run, target=TARGET):
        return report((FIXTURES / f"{run}.log").read_text(), "./vm", target, "test-commit")[0]

    def test_real_panic_and_corpus(self):
        # report() opens the input the log names relative to the working
        # directory, as the workflow runs it from the repository root.
        data = (CORPUS / "3fd49d1954a707ba").read_bytes()
        previous = os.getcwd()
        with tempfile.TemporaryDirectory() as root:
            named = Path(root) / "vm/testdata/fuzz" / TARGET / "3fd49d1954a707ba"
            named.parent.mkdir(parents=True)
            named.write_bytes(data)
            os.chdir(root)
            try:
                result = self.real_report(41882671144)
            finally:
                os.chdir(previous)
        self.assertEqual(result["kind"], "panic")
        self.assertIn("invalid memory address", result["first_error"])
        self.assertEqual(result["barn_frames"][0], {
            "function": "github.com/MongooseMoo/barn/db/store.(*StoreTxn).live",
            "location": "db/store/store_txn.go:260"})
        self.assertEqual(result["input_path"], f"vm/testdata/fuzz/{TARGET}/3fd49d1954a707ba")
        self.assertEqual(result["input_text"], data.decode("utf-8", errors="replace"))
        self.assertFalse(result["input_text"].startswith("Input unavailable"))
        self.assertEqual(result["repro"],
                         f"timeout --kill-after=5s 60s go test ./vm -run '{TARGET}/3fd49d1954a707ba'")

    def test_real_hang_wording(self):
        for run, name in [(42201471629, "1aa755cc0c129f9b"),
                          (42009421620, "f10bcff0e9a20440"),
                          (41680879951, "9b691aff745e0426")]:
            with self.subTest(run=run):
                result = self.real_report(run)
                self.assertEqual(result["kind"], "hang")
                self.assertIn("hung or terminated unexpectedly: exit status 2", result["first_error"])
                self.assertTrue(result["input_path"].endswith(name))
                self.assertEqual(result["barn_frames"], [])

    def test_dead_worker_crash_output_after_hang_is_a_panic(self):
        # The campaign step appends internal/fuzzcrash's crash files to the
        # log after go test. This one is a real file from that package's test.
        crash = ("panic: fuzzcrash helper panic\n\n"
                 "goroutine 8 [running]:\n"
                 "github.com/MongooseMoo/barn/internal/fuzzcrash_test.TestPanicOffTestGoroutineReachesCrashFile.gowrap1()\n"
                 "\tC:/Users/Q/code/barn-fuzz-crash-output/internal/fuzzcrash/fuzzcrash_test.go:18 +0x1b\n")
        log = (FIXTURES / "42201471629.log").read_text() + crash
        result = report(log, "./vm", TARGET, "test-commit")[0]
        self.assertEqual(result["kind"], "panic")
        self.assertEqual(result["first_error"], "panic: fuzzcrash helper panic")
        self.assertEqual(result["barn_frames"][0]["function"],
                         "github.com/MongooseMoo/barn/internal/fuzzcrash_test.TestPanicOffTestGoroutineReachesCrashFile.gowrap1")

    def test_parser_build_reports_storage_error_before_go_summary(self):
        first = "iter: mkdir /work/_temp/go-tmp/go-build1106915950/b048/: no space left on device"
        log = ("go version go1.27.4 linux/amd64\n" + first + "\n"
               "weak: mkdir /work/_temp/go-tmp/go-build1106915950/b146/: no space left on device\n"
               "FAIL\tgithub.com/MongooseMoo/barn/parser [build failed]\n")
        result = report(log, "./parser", "FuzzParseFormatRoundTrip", "test-commit")[0]
        self.assertEqual((result["kind"], result["first_error"]), ("infrastructure", first))
        self.assertIsNone(result["input_path"])

    def test_real_sibling_signal_is_infrastructure(self):
        result = self.real_report(42009421620, "FuzzSourceExecution")
        self.assertEqual(result["kind"], "infrastructure")
        self.assertEqual(result["first_error"], "signal: terminated")
        self.assertIsNone(result["repro"])

    def test_failed_check_and_metadata(self):
        result = report("go version go1.27.1 linux/amd64\n--- FAIL: FuzzCheck\n"
                        "    check_test.go:42: got 1, want 2\n", "./vm", "FuzzCheck", "commit")[0]
        self.assertEqual(result["kind"], "failed check")
        self.assertEqual(result["first_error"], "check_test.go:42: got 1, want 2")
        self.assertEqual(result["commit"], "commit")
        self.assertEqual(result["go_version"], "go version go1.27.1 linux/amd64")

    def test_failed_check_signature_is_its_location_and_message(self):
        # Real native tee log of a FuzzReadDatabase failed check (no stack).
        log = (FIXTURES / "native" / "42692025227-baseline.log").read_text()
        result = report(log, "./db/format", "FuzzReadDatabase", "commit")[0]
        self.assertEqual(result["kind"], "failed check")
        self.assertEqual(result["barn_frames"], [])
        self.assertEqual(result["signature"], hashlib.sha256(
            b"FuzzReadDatabase|failed check|reader_fuzz_test.go:82: round-trip verification failed: "
            b"suspended task N frame N locals differs").hexdigest())
        # Another check line in the same target is another finding.
        other = report(log.replace("reader_fuzz_test.go:82:", "reader_fuzz_test.go:97:"),
                       "./db/format", "FuzzReadDatabase", "commit")[0]
        self.assertNotEqual(result["signature"], other["signature"])
        # The same check with input-dependent message values is the same finding.
        same = report(log.replace("suspended task 0 frame 0 locals differs",
                                  "suspended task 3 frame 7 locals differs"),
                      "./db/format", "FuzzReadDatabase", "commit")[0]
        self.assertEqual(result["signature"], same["signature"])

    def test_real_failed_checks_split_by_message_and_join_repeats(self):
        # Every failed-check report on issues #681, #693, #707, #721 and #722
        # (2026-11-11). One check line carried several bugs: #722 took 11
        # "property definitions/order differs" reports as comments and #707
        # a WriteCheckpoint failure, so none of them started a repair.
        records = json.loads((FIXTURES / "failed-check-reports-2026-11-11.json").read_text(encoding="utf-8"))
        findings = ["locals differs", "last_move differs", "property definitions/order differs",
                    "uninterrupted return", "write queued task", "too many local variables"]
        signatures = {}
        for record in records:
            finding = next(f for f in findings if f in record["first_error"])
            log = f"--- FAIL: {record['target']}\n    {record['first_error']}\n"
            result = report(log, "./pkg", record["target"], "commit")[0]
            self.assertEqual((result["kind"], result["first_error"]), ("failed check", record["first_error"]))
            signatures.setdefault(finding, set()).add(result["signature"])
        self.assertEqual(sorted(signatures), sorted(findings))
        for finding, found in signatures.items():
            self.assertEqual(len(found), 1, finding)
        self.assertEqual(len(set().union(*signatures.values())), len(findings))

    def test_real_toast_differential_divergence(self):
        # Real output of scripts/fuzz_differential.py over the runner's fuzz
        # cache, run inside WSL Debian (2026-11-06).
        log = (FIXTURES / "toast-differential-2026-11-06.txt").read_text()
        result = report(log, "./scripts", "ToastDifferential", "commit")[0]
        self.assertEqual(result["kind"], "divergence")
        self.assertEqual(result["first_error"],
                         "## divergence (16)\n- toast: `compile 0`\n- barn: `raised E_TYPE`\n"
                         "- toast binary: `/root/src/toaststunt/build-release/moo` sha256 "
                         "`72fb1cf96cb303647a8ee72808e7c1ff62a491ecf44f547e6757e71ba2402bde` "
                         "version `ToastStunt version 2.7.3_5`")
        self.assertEqual(result["input_path"], "0ede3170ad3ee915")
        self.assertEqual(result["input_text"], "{\"\"/@`A!ANY=>{}'};")
        self.assertIsNone(result["repro"])
        self.assertEqual(result["go_version"], "go version go1.27.1 linux/amd64")
        # Program text in the report never reclassifies it, and the same
        # first divergence keeps the same signature.
        self.assertEqual(report(log + "\npanic: in a program\n", "./scripts", "ToastDifferential",
                                "other")[0]["signature"], result["signature"])
        # A run that compared nothing (exit 2) has no divergence section.
        self.assertEqual(report(log.split("## divergence")[0], "./scripts", "ToastDifferential",
                                "commit")[0]["kind"], "infrastructure")

    def test_real_differential_divergence_with_lane_lines(self):
        # Lines 1-11, 144-167 and 383-406 of report.md from run 43737913398's
        # fuzz-failure-ToastDifferential artifact. Since structured inputs
        # joined the differential, each entry names its lane (and choice bytes)
        # before the program; the reporter took this for an infrastructure
        # failure whose first error was "- barn: `Error: E_MAXREC`" (#811).
        log = (FIXTURES / "toast-differential-43737913398-excerpt.txt").read_text()
        result = report(log, "./scripts", "ToastDifferential", "commit")[0]
        self.assertEqual(result["kind"], "divergence")
        self.assertEqual(result["first_error"],
                         "## divergence (1139)\n- toast: `compile 0`\n- barn: `raised E_VARNF`\n"
                         "- toast binary: `/opt/actions-runner-4/_work/barn/barn/toaststunt/build/moo` sha256 "
                         "`fe12ce61e32fb0897dd1bb02161cc9c6c04d8fca92799d5f0a4cc3940359f7fd` "
                         "version `ToastStunt version 2.7.3_5`")
        self.assertEqual(result["input_path"], "057a80b7a76c042f5595433bb6c99aa4c02880bfe275677ab749245b8e3b63a0")
        self.assertEqual(result["input_text"], "{a,} = {1}; return rest;")
        # A structured entry, with its choice bytes, is read the same way.
        structured = log.split("### F00036")[0] + "### F02528" + log.split("### F02528")[1]
        result = report(structured, "./scripts", "ToastDifferential", "commit")[0]
        self.assertEqual(result["kind"], "divergence")
        self.assertEqual(result["input_path"], "0103b533acb6e9cff0fdcf3452958c0415f02254d776e9d878644502b246a746")
        self.assertTrue(result["input_text"].startswith("n = 64;\n"))
        self.assertTrue(result["input_text"].endswith("\nn;"))
        self.assertIn("- barn: `raised E_TYPE`", result["first_error"])

    def test_saved_crash_signal_is_a_finding(self):
        # Synthetic: installed Go 1.27.1 src/internal/fuzz/worker.go:186
        # formats "fuzzing process hung or terminated unexpectedly: %v".
        # sys_posix.go:116-128 identifies SIGSEGV as a crash signal.
        log = ("fuzzing process hung or terminated unexpectedly: signal: segmentation fault\n"
               f"Failing input written to testdata/fuzz/{TARGET}/synthetic-crash\n")
        result = report(log, "./vm", TARGET, "commit")[0]
        self.assertEqual(result["kind"], "crash signal")
        self.assertIn("signal: segmentation fault", result["first_error"])
        self.assertEqual(result["input_path"], f"vm/testdata/fuzz/{TARGET}/synthetic-crash")
        self.assertEqual(result["repro"],
                         f"timeout --kill-after=5s 60s go test ./vm -run '{TARGET}/synthetic-crash'")

    def test_unattributed_differential_panic_is_a_finding_with_native_evidence(self):
        result = report(UNATTRIBUTED_DIFFERENTIAL_PANIC, "./scripts", "ToastDifferential", "commit")[0]
        self.assertEqual(result["kind"], "panic")
        self.assertEqual(result["first_error"], "Error: internal error: boom")
        self.assertIn('recovered Barn panics: ["Error: internal error: boom"]', result["log_tail"])
        self.assertEqual(result["barn_frames"], [])
        self.assertIsNone(result["input_path"])
        self.assertIsNone(result["input_text"])
        self.assertIsNone(result["repro"])
        other = report(UNATTRIBUTED_DIFFERENTIAL_PANIC.replace("boom", "other native error"),
                       "./scripts", "ToastDifferential", "commit")[0]
        self.assertNotEqual(result["signature"], other["signature"])

    def test_empty_or_malformed_panic_summary_does_not_invent_a_finding(self):
        for value in ('[]', 'not JSON', '{}', '["other error"]'):
            with self.subTest(value=value):
                log = "- recovered Barn panics: " + value
                self.assertEqual(report(log, "./scripts", "ToastDifferential", "commit")[0]["kind"],
                                 "infrastructure")
        self.assertEqual(report(UNATTRIBUTED_DIFFERENTIAL_PANIC, "./scripts", "ToastDifferential",
                                "commit", "skipped")[0]["kind"], "infrastructure")

    def test_non_crash_signal_without_saved_input_is_infrastructure(self):
        # Synthetic: installed Go 1.27.1 src/internal/fuzz/worker.go:170-176
        # formats "fuzzing process terminated by unexpected signal; no crash will be recorded: %v".
        log = "fuzzing process terminated by unexpected signal; no crash will be recorded: signal: killed\n"
        result = report(log, "./vm", TARGET, "commit")[0]
        self.assertEqual(result["kind"], "infrastructure")
        self.assertEqual(result["first_error"], log.strip())
        self.assertIsNone(result["input_path"])
        self.assertIsNone(result["repro"])

    def test_saved_input_overrides_infrastructure_markers(self):
        for marker in ["signal: terminated", "FAIL ./vm [setup failed]", "FAIL ./vm [build failed]", ""]:
            for outcome in ["failure", "skipped"]:
                with self.subTest(marker=marker, outcome=outcome):
                    log = marker + f"\nFailing input written to testdata/fuzz/{TARGET}/saved\n"
                    self.assertNotEqual(report(log, "./vm", TARGET, "commit", outcome)[0]["kind"],
                                        "infrastructure")

    def test_setup_and_signals(self):
        for log in ["", "FAIL ./vm [setup failed]", "vm.go:42: undefined: missing\nFAIL ./vm [build failed]", "signal: killed",
                    "fuzzing process terminated by unexpected signal; no crash will be recorded: signal: terminated"]:
            self.assertEqual(report(log, "./vm", TARGET, "commit")[0]["kind"], "infrastructure")
        self.assertEqual(report("panic: tool setup", "./vm", TARGET, "commit", "skipped")[0]["kind"],
                         "infrastructure")

    def test_caps_and_missing_input(self):
        log = f"Failing input written to testdata/fuzz/{TARGET}/missing\n" + "x" * 20000
        result = report(log, "./vm", TARGET, "commit")[0]
        self.assertIn("Input unavailable:", result["input_text"])
        self.assertLessEqual(len(result["log_tail"]), TAIL_LIMIT)
        with patch("pathlib.Path.open", mock_open(read_data=b"x" * (INLINE_LIMIT + 1))):
            self.assertTrue(report(log, "./vm", TARGET, "commit")[0]["input_text"].endswith("[truncated]"))

    def test_signature_ignores_addresses_but_distinguishes_frames_and_kinds(self):
        def summary(function, address="0x123", kind="panic: error"):
            return report(f"{kind}\n{function}({address})\n /src/vm.go:1 +0x123", "./vm", TARGET, "c")[0]
        frame = "github.com/MongooseMoo/barn/vm.(*VM).Resume"
        a = summary(frame)
        self.assertEqual(a["signature"], summary(frame, "0x456")["signature"])
        self.assertNotEqual(a["signature"], summary(frame + "Other")["signature"])
        self.assertNotEqual(a["signature"], summary(frame, kind="signal: terminated")["signature"])

    def test_summary_keeps_each_distinct_signature_once_with_its_count(self):
        # Synthetic night: the loop kept one log per failed campaign. A panic
        # was found, then a hang, then the same panic again from another input.
        panic = ("panic: runtime error: index out of range\n"
                 "github.com/MongooseMoo/barn/vm.(*VM).Resume(0x{})\n /src/vm.go:1 +0x12\n"
                 f"Failing input written to testdata/fuzz/{TARGET}/{{}}\n")
        hang = ("fuzzing process hung or terminated unexpectedly: exit status 2\n"
                f"Failing input written to testdata/fuzz/{TARGET}/bbbb\n")
        logs = [panic.format("1", "aaaa"), hang, panic.format("2", "cccc")]
        summary = summarize(logs, "./vm", TARGET, "commit")
        self.assertEqual([(r["kind"], r["count"]) for r in summary], [("panic", 2), ("hang", 1)])
        self.assertEqual(summary[0]["input_path"], f"vm/testdata/fuzz/{TARGET}/aaaa")
        self.assertEqual(summary[1]["input_path"], f"vm/testdata/fuzz/{TARGET}/bbbb")

    def test_summary_without_logs_reports_the_failed_job(self):
        for outcome in ["failure", "skipped"]:
            summary = summarize([], "./vm", TARGET, "commit", outcome)
            self.assertEqual([(r["kind"], r["count"]) for r in summary], [("infrastructure", 1)])

    def test_real_fixtures_summarize_like_single_reports(self):
        logs = [(FIXTURES / f"{run}.log").read_text() for run in (41882671144, 42201471629)]
        summary = summarize(logs, "./vm", TARGET, "commit")
        self.assertEqual([r["kind"] for r in summary], ["panic", "hang"])
        self.assertEqual(summary[0]["signature"], report(logs[0], "./vm", TARGET, "commit")[0]["signature"])


def decoded_record(body):
    """The bytes a repair agent recreates from an issue body, and the sha256 it checks."""
    match = re.search(r"sha256 ([0-9a-f]{64})\. .*?```base64\n(.*?)\n```", body, re.S)
    return (base64.b64decode(match[2]), match[1]) if match else (None, None)


class FakeGitHub:
    """Records REST calls in order; returns what publish() reads back."""

    def __init__(self, issues=(), fail=(), commit_date="2026-11-10T06:00:00Z"):
        self.issues, self.fail, self.calls = list(issues), set(fail), []
        self.commit_date = commit_date

    def __call__(self, method, path, payload=None):
        self.calls.append((method, path, payload))
        if (method, path) in self.fail:
            raise RuntimeError(f"{method} {path}: HTTP 500")
        if method == "GET" and path.startswith("/commits/"):
            return {"commit": {"committer": {"date": self.commit_date}}}
        if method == "GET":
            return self.issues
        if path == "/issues":
            return {"number": 999, "body": payload["body"]}
        return None

    def names(self):
        return [path.split("?")[0] for _, path, _ in self.calls if not path.startswith("/issues?")]


class PublishTests(unittest.TestCase):
    def run_publish(self, reports, issues=(), **kwargs):
        github = FakeGitHub(issues)
        status = publish(reports, github, "./vm", "FuzzTarget", "https://run", **kwargs)
        return status, github

    def test_new_signature_dispatches_and_repeat_comments(self):
        result = summarize(["panic: failure"], "./vm", "FuzzTarget", "commit")
        _, github = self.run_publish(result, [{"number": 5, "body": "old signature"}])
        self.assertEqual(github.names(), ["/issues", "/actions/workflows/claude-fix.yml/dispatches"])
        self.assertEqual(github.calls[1][2]["labels"], ["claude-fix"])
        self.assertEqual(github.calls[2][2], {"ref": "master", "inputs": {"issue_number": "999"},
                                            "return_run_details": True})
        body = github.calls[1][2]["body"]
        _, github = self.run_publish(result, [{"number": 12, "body": body}])
        self.assertEqual(github.names(), ["/issues/12/comments"])

    def closed_issue(self, closed_at, number=20):
        body = issue_body(summarize(["panic: failure"], "./vm", "FuzzTarget", "commit")[0],
                          "./vm", "FuzzTarget", "https://run", None)
        return {"number": number, "body": body, "state": "closed", "closed_at": closed_at}

    def test_issue_closed_after_the_fuzzed_commit_gets_the_repeat(self):
        # A cycle still fuzzing a commit from before the fix (#698 then #707).
        result = summarize(["panic: failure"], "./vm", "FuzzTarget", "commit")
        _, github = self.run_publish(result, [self.closed_issue("2026-11-10T06:26:13Z")])
        self.assertEqual(github.names(), ["/commits/commit", "/issues/20/comments"])
        self.assertIn("Commit commit predates this issue's closing", github.calls[-1][2]["body"])

    def test_issue_closed_before_the_fuzzed_commit_is_a_regression(self):
        result = summarize(["panic: failure"], "./vm", "FuzzTarget", "commit")
        _, github = self.run_publish(result, [self.closed_issue("2026-11-10T05:00:00Z")])
        self.assertEqual(github.names(),
                         ["/commits/commit", "/issues", "/actions/workflows/claude-fix.yml/dispatches"])

    def test_open_issue_wins_over_closed_ones_without_a_commit_lookup(self):
        result = summarize(["panic: failure"], "./vm", "FuzzTarget", "commit")
        open_issue = {**self.closed_issue(None, number=30), "state": "open"}
        _, github = self.run_publish(result, [self.closed_issue("2026-11-10T06:26:13Z"), open_issue])
        self.assertEqual(github.names(), ["/issues/30/comments"])

    def test_open_explained_issue_gets_no_comment_and_one_summary_line(self):
        # #1099 and #1139: the repair stated the shared cause and stopped; each
        # cycle's comment on them carried nothing new.
        result = summarize(["panic: failure"], "./vm", "FuzzTarget", "commit")
        explained = {**self.closed_issue(None, number=40), "state": "open",
                     "labels": [{"name": "claude-fix"}, {"name": "fuzz-explained"}]}
        with tempfile.TemporaryDirectory() as directory:
            summary = Path(directory) / "summary.md"
            with patch.dict(os.environ, {"GITHUB_STEP_SUMMARY": str(summary)}):
                _, github = self.run_publish(result, [explained])
            self.assertEqual(github.names(), [])
            self.assertEqual(summary.read_text(encoding="utf-8"),
                             f"fuzz-signature {result[0]['signature'][:12]}: explained on #40; not commented\n")

    def test_open_unexplained_issue_is_still_commented(self):
        result = summarize(["panic: failure"], "./vm", "FuzzTarget", "commit")
        unexplained = {**self.closed_issue(None, number=41), "state": "open",
                       "labels": [{"name": "claude-fix"}, {"name": "repair-needs-attention"}]}
        _, github = self.run_publish(result, [unexplained])
        self.assertEqual(github.names(), ["/issues/41/comments"])

    def test_explained_label_does_not_change_the_closed_issue_path(self):
        result = summarize(["panic: failure"], "./vm", "FuzzTarget", "commit")
        closed = {**self.closed_issue("2026-11-10T05:00:00Z"), "labels": [{"name": "fuzz-explained"}]}
        _, github = self.run_publish(result, [closed])
        self.assertEqual(github.names(),
                         ["/commits/commit", "/issues", "/actions/workflows/claude-fix.yml/dispatches"])

    def test_explained_closed_issue_does_not_silence_an_open_one(self):
        result = summarize(["panic: failure"], "./vm", "FuzzTarget", "commit")
        closed = {**self.closed_issue("2026-11-10T06:26:13Z"), "labels": [{"name": "fuzz-explained"}]}
        open_issue = {**self.closed_issue(None, number=30), "state": "open", "labels": []}
        _, github = self.run_publish(result, [closed, open_issue])
        self.assertEqual(github.names(), ["/issues/30/comments"])

    def test_each_distinct_signature_is_reported_once(self):
        first = ("panic: first\ngithub.com/MongooseMoo/barn/vm.(*VM).Resume()\n /src/vm.go:1 +0x1\n"
                 "Failing input written to testdata/fuzz/FuzzTarget/aaaa\n")
        second = ("panic: second\ngithub.com/MongooseMoo/barn/vm.(*VM).Step()\n /src/vm.go:2 +0x1\n"
                  "Failing input written to testdata/fuzz/FuzzTarget/bbbb\n")
        result = summarize([first, second, first], "./vm", "FuzzTarget", "commit")
        _, github = self.run_publish(result)
        dispatch = "/actions/workflows/claude-fix.yml/dispatches"
        self.assertEqual(github.names(), ["/issues", dispatch, "/issues", dispatch])
        self.assertIn("Campaigns in this report that found it: 2", github.calls[1][2]["body"])
        self.assertIn("Campaigns in this report that found it: 1", github.calls[3][2]["body"])

    def test_infrastructure_never_dispatches_or_labels(self):
        _, github = self.run_publish(summarize(["signal: terminated"], "./vm", "FuzzTarget", "commit"))
        self.assertEqual(github.names(), ["/issues"])
        self.assertIn("infrastructure failure", github.calls[1][2]["title"])
        self.assertEqual(github.calls[1][2]["labels"], [])

    def test_unattributed_differential_panic_dispatches_with_native_evidence(self):
        result = summarize([UNATTRIBUTED_DIFFERENTIAL_PANIC], "./scripts", "ToastDifferential", "commit")
        github = FakeGitHub()
        publish(result, github, "./scripts", "ToastDifferential", "https://run")
        self.assertEqual(github.calls[1][2]["labels"], ["claude-fix"])
        self.assertIn("Error: internal error: boom", github.calls[1][2]["body"])

    def test_body_keeps_corpus_fences_inside_code_block(self):
        result = summarize(["panic: failure"], "./vm", "FuzzTarget", "commit")
        result[0].update(input_text="go test fuzz v1\n```\n@someone", input_path="input", repro="bounded command")
        _, github = self.run_publish(result)
        body = github.calls[1][2]["body"]
        self.assertIn("````text\ngo test fuzz v1\n```\n@someone\n````", body)
        self.assertIn("bounded command", body)

    def test_reporting_error_is_raised(self):
        github = FakeGitHub(fail={("POST", "/issues")})
        with self.assertRaisesRegex(RuntimeError, "HTTP 500"):
            publish(summarize(["panic: failure"], "./vm", "FuzzTarget", "commit"), github,
                    "./vm", "FuzzTarget", "https://run")

    def test_only_confirmed_rate_limit_rejections_are_retried(self):
        env = {"GITHUB_API_URL": "http://fixture.invalid", "GITHUB_REPOSITORY": "owner/repo",
               "GITHUB_TOKEN": "fake"}
        for code, headers, attempts in ((429, {"retry-after": "17"}, 2), (403, {}, 1), (502, {}, 1)):
            with self.subTest(code=code):
                error = urllib.error.HTTPError("http://fixture.invalid", code, "failure", headers, BytesIO(b"{}"))
                accepted = MagicMock()
                accepted.__enter__.return_value.status = 204
                with (patch.dict(os.environ, env), patch("fuzz_report.time.sleep") as wait,
                      patch("fuzz_report.urllib.request.urlopen", side_effect=[error, accepted]) as request):
                    if attempts == 2:
                        self.assertIsNone(github_api()("POST", REPAIR_DISPATCH))
                        wait.assert_called_once_with(17)
                    else:
                        with self.assertRaisesRegex(RuntimeError, f"HTTP {code}"):
                            github_api()("POST", REPAIR_DISPATCH)
                        wait.assert_not_called()
                    self.assertEqual(request.call_count, attempts)


def step_script(workflow, name):
    """The run: script of the named step, with this test's matrix values."""
    step = workflow.split(f"name: {name}\n", 1)[1]
    lines = step.split("        run: |\n", 1)[1].splitlines()
    body = []
    for line in lines:
        if line.strip() and not line.startswith("          "):
            break
        body.append(line)
    return (textwrap.dedent("\n".join(body))
            .replace("${{ matrix.package }}", "./vm").replace("${{ matrix.target }}", "FuzzT"))


class CampaignStepTests(unittest.TestCase):
    """Runs fuzz.yml's own campaign and reporter steps with a fake go and GitHub API."""

    FAKE_GO = r"""#!/usr/bin/env bash
if [ "$1" = version ]; then echo "go version go1.27.1 linux/amd64"; exit 0; fi
n=$(( $(cat "$WORK/attempts" 2>/dev/null || echo 0) + 1 )); echo "$n" > "$WORK/attempts"
echo "attempt $n" >> "$WORK/sequence"
echo "$*" >> "$WORK/arguments"
echo "$TMPDIR $GOTMPDIR $([ -d "$TMPDIR" ] && echo exists)" >> "$WORK/tempdirs"
[ -n "${GITHUB_TOKEN:-}" ] && echo "token reached go test" >> "$WORK/sequence"
if [ "$n" = 1 ]; then
  mkdir -p vm/testdata/fuzz/FuzzT
  cp "$WORK/record" vm/testdata/fuzz/FuzzT/abcd
  echo "--- FAIL: FuzzT"
  echo "    x_test.go:1: boom"
  echo "    Failing input written to testdata/fuzz/FuzzT/abcd"
  exit 1
fi
echo "fuzz: elapsed: 1s, execs: 10 (10/sec), new interesting: 0 (total: 1)"
"""

    def setUp(self):
        self.bash = shutil.which("bash")
        if self.bash is None:
            self.skipTest("bash is required to run the workflow step")
        self.work = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.work, True)
        (self.work / "scripts").mkdir()
        for name in ("fuzz_report.py", "fuzz_retention.py"):
            shutil.copy(ROOT / "scripts" / name, self.work / "scripts" / name)
        (self.work / "vm").mkdir()
        bin_dir = self.work / "bin"
        bin_dir.mkdir()
        (bin_dir / "go").write_text(self.FAKE_GO, newline="\n")
        (bin_dir / "python3").write_text(f'#!/bin/sh\nexec "{Path(sys.executable).as_posix()}" "$@"\n',
                                         newline="\n")
        for tool in ("go", "python3"):
            (bin_dir / tool).chmod(0o755)
        self.api_calls, self.failing, self.created = [], set(), []
        test = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def log_message(self, *args):
                pass

            def reply(self, method):
                length = int(self.headers.get("Content-Length") or 0)
                payload = json.loads(self.rfile.read(length)) if length else None
                path = self.path.removeprefix("/repos/test/barn")
                with open(test.work / "sequence", "a") as sequence:
                    sequence.write(f"{method} {path.split('?')[0]}\n")
                test.api_calls.append((method, path, payload))
                if (method, path) in test.failing:
                    status, data = 500, {"message": "boom"}
                elif method == "GET":
                    status, data = 200, test.created
                elif path == "/issues":
                    test.created.append({"number": 7, "body": payload["body"]})
                    status, data = 201, {"number": 7}
                else:
                    status, data = 204, None
                self.send_response(status)
                self.end_headers()
                if data is not None:
                    self.wfile.write(json.dumps(data).encode())

            def do_GET(self):
                self.reply("GET")

            def do_POST(self):
                self.reply("POST")

        self.server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        threading.Thread(target=self.server.serve_forever, daemon=True).start()
        self.addCleanup(self.server.server_close)
        self.addCleanup(self.server.shutdown)
        temp = self.work / "runner-temp"
        temp.mkdir()
        self.env = {**os.environ, "PATH": f"{bin_dir.as_posix()}{os.pathsep}{os.environ['PATH']}",
                    "WORK": self.work.as_posix(), "RUNNER_TEMP": temp.as_posix(),
                    "GITHUB_OUTPUT": (self.work / "output").as_posix(), "GOCACHE": (self.work / "cache").as_posix(),
                    "GITHUB_SHA": "commit", "GITHUB_TOKEN": "token", "GITHUB_REPOSITORY": "test/barn",
                    "GITHUB_API_URL": f"http://127.0.0.1:{self.server.server_port}",
                    "GITHUB_SERVER_URL": "https://github.com", "GITHUB_RUN_ID": "1", "GITHUB_RUN_ATTEMPT": "1",
                    "FUZZ_PACKAGE": "./vm", "FUZZ_TARGET": "FuzzT", "FUZZ_MINUTES": "30",
                    "CAMPAIGN_OUTCOME": "failure",
                    "ARTIFACT_URL": "https://artifact"}
        self.env.pop("BARN_FUZZ_WORKERS", None)
        workflow = (ROOT / ".github/workflows/fuzz.yml").read_text()
        self.campaign = step_script(workflow, "Fuzz ${{ matrix.target }}")
        self.reporter = step_script(workflow, "Open failure issues")

    def run_step(self, script):
        # Actions runs `shell: bash` as bash --noprofile --norc -eo pipefail.
        path = self.work / "step.sh"
        path.write_text(script, newline="\n")
        return subprocess.run([self.bash, "--noprofile", "--norc", "-eo", "pipefail", path.as_posix()],
                              cwd=self.work, env=self.env, text=True, capture_output=True, timeout=120)

    def sequence(self):
        return (self.work / "sequence").read_text().splitlines()

    def logs(self):
        return sorted(p.name for p in (self.work / "runner-temp/fuzz-logs").iterdir())

    def test_finding_is_reported_with_its_exact_record_before_the_next_attempt(self):
        record = b'go test fuzz v1\nstring("caf\xc3\xa9 ``` \\x00")\n'
        (self.work / "record").write_bytes(record)
        result = self.run_step(self.campaign)
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
        dispatch = "POST /actions/workflows/claude-fix.yml/dispatches"
        self.assertEqual(self.sequence(), ["attempt 1", "GET /issues", "POST /issues", dispatch, "attempt 2"])
        issue = self.api_calls[1][2]
        self.assertEqual(issue["labels"], ["claude-fix"])
        self.assertEqual(self.api_calls[2][2], {"ref": "master", "inputs": {"issue_number": "7"},
                                             "return_run_details": True})
        data, digest = decoded_record(issue["body"])
        self.assertEqual(data, record)
        self.assertEqual(digest, hashlib.sha256(record).hexdigest())
        self.assertIn("uploaded as artifact fuzz-failure-FuzzT when this job ends", issue["body"])
        self.assertEqual(self.logs(), ["reported-001.log", "success-002.log"])
        self.assertIn("cycle=finding", (self.work / "output").read_text())
        # The finding is kept for the artifact step, and nothing is reported twice.
        self.assertEqual((self.work / "vm/testdata/fuzz/FuzzT/abcd").read_bytes(), record)
        result = self.run_step(self.reporter)
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertEqual(len(self.api_calls), 3)

    def test_each_attempt_fuzzes_for_the_time_left_in_the_lane_minutes(self):
        (self.work / "record").write_bytes(b'go test fuzz v1\nstring("x")\n')
        self.failing = {("POST", "/issues")}
        self.env["FUZZ_MINUTES"] = "5"
        result = self.run_step(self.campaign)
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
        attempts = [line for line in (self.work / "arguments").read_text().splitlines() if line != "version"]
        self.assertEqual(len(attempts), 2)
        for line in attempts:
            fuzztime = int(re.search(r"-fuzztime=(\d+)s", line)[1])
            self.assertTrue(240 < fuzztime <= 300, line)
            self.assertIn(f"-timeout={fuzztime + 600}s", line)
            self.assertIn(" -parallel=4 ", line)

    def test_a_runner_sets_the_number_of_fuzz_workers(self):
        (self.work / "record").write_bytes(b'go test fuzz v1\nstring("x")\n')
        self.failing = {("POST", "/issues")}
        self.env["BARN_FUZZ_WORKERS"] = "10"
        self.run_step(self.campaign)
        attempts = [line for line in (self.work / "arguments").read_text().splitlines() if line != "version"]
        self.assertTrue(attempts)
        for line in attempts:
            self.assertIn(" -parallel=10 ", line)

    def test_test_temp_files_are_on_tmpfs_and_builds_on_disk(self):
        # Checkpoint fsyncs on the guest's disk held an input past Go's 60 s
        # per-input limit (#801); the job's tmpfs directory is removed at its end.
        (self.work / "record").write_bytes(b'go test fuzz v1\nstring("x")\n')
        self.failing = {("POST", "/issues")}
        self.run_step(self.campaign)
        temp = self.env["RUNNER_TEMP"]
        for line in (self.work / "tempdirs").read_text().splitlines():
            self.assertEqual(line, f"/dev/shm/barn-fuzz-1-FuzzT {temp}/go-tmp exists")
        workflow = (ROOT / ".github/workflows/fuzz.yml").read_text()
        result = self.run_step(step_script(workflow, "Remove this job's disposable build cache"))
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        # Through bash: on Windows, Python's /dev/shm is not Git Bash's.
        self.assertEqual(self.run_step("test ! -e /dev/shm/barn-fuzz-1-FuzzT").returncode, 0)

    def test_failed_replay_reports_storage_error_without_a_campaign(self):
        workflow = (ROOT / ".github/workflows/fuzz.yml").read_text()
        self.addCleanup(self.run_step, step_script(workflow, "Remove this job's disposable build cache"))
        error = "OSError: [Errno 28] No space left on device: '/work/barn/barn/.fuzz/go-cache/51561524018-FuzzStructuredCompileVerifiable/fuzz/github.com/MongooseMoo/barn/compiler/FuzzStructuredCompileVerifiable/42503ad24ff34f46bf168b8d5d5e313da0ab18a77a8f9dba5773944a24535f78'"
        (self.work / "scripts/fuzz_retention.py").write_text(f"import sys\nsys.exit({error!r})\n")
        self.env["REPLAY_LOG"] = "/dev/shm/barn-fuzz-1-FuzzT/replay-1.log"
        replay = self.run_step(step_script(workflow, "Replay retained corpus into native cache"))
        self.assertEqual(replay.returncode, 1, replay.stdout + replay.stderr)
        self.assertIn(error, replay.stdout + replay.stderr)
        self.env["CAMPAIGN_OUTCOME"] = "skipped"
        result = self.run_step(self.reporter)
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertEqual(self.sequence(), ["GET /issues", "POST /issues"])
        self.assertIn(error, self.api_calls[1][2]["body"])
        self.assertEqual(self.api_calls[1][2]["labels"], [])

    def test_failed_report_is_visible_and_retried_when_the_job_ends(self):
        (self.work / "record").write_bytes(b'go test fuzz v1\nstring("x")\n')
        self.failing = {("POST", "/issues")}
        result = self.run_step(self.campaign)
        self.assertEqual(result.returncode, 1)
        self.assertIn("::error::Reporting vm/testdata/fuzz/FuzzT/abcd failed", result.stdout)
        self.assertEqual(self.sequence(), ["attempt 1", "GET /issues", "POST /issues", "attempt 2"])
        self.assertEqual(self.logs(), ["run-001.log", "success-002.log"])
        self.failing = set()
        result = self.run_step(self.reporter)
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertEqual([f"{m} {p.split('?')[0]}" for m, p, _ in self.api_calls[2:]],
                         ["GET /issues", "POST /issues", "POST /actions/workflows/claude-fix.yml/dispatches"])
        self.assertIn("Failing inputs: https://artifact", self.api_calls[3][2]["body"])

    def test_record_too_large_for_an_issue_is_reported_with_its_artifact(self):
        (self.work / "record").write_bytes(b'go test fuzz v1\nstring("' + b"x" * RECORD_LIMIT + b'")\n')
        result = self.run_step(self.campaign)
        self.assertEqual(result.returncode, 1)
        self.assertIn("::notice::", result.stdout)
        self.assertEqual(self.sequence(), ["attempt 1", "attempt 2"])
        self.assertEqual(self.logs(), ["run-001.log", "success-002.log"])
        result = self.run_step(self.reporter)
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        body = self.api_calls[1][2]["body"]
        self.assertIn("too large for an issue; use the failing-input artifact", body)
        self.assertEqual(decoded_record(body), (None, None))
        self.assertIn("Failing inputs: https://artifact", body)
        self.assertEqual(len(self.api_calls), 3)
        self.assertIn(f"{DEFERRED}) echo \"::notice::", self.campaign)


if __name__ == "__main__":
    unittest.main()
