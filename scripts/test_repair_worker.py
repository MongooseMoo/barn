from pathlib import Path
import json
import subprocess
import sys
import tempfile
import types
import unittest
from unittest import mock

import repair_worker


def run_process(labels, stage="repair", outcome="policy-block"):
    """process() on item 1124 with a fake API and this Codex outcome; (done, label changes, dispatches)."""
    calls = []

    def api(path, *args):
        calls.append((path, args))
        if path.endswith("/labels") and not args:
            return [{"name": name} for name in labels]
        if "/pulls?" in path or "/comments?" in path:
            return []
        if path.endswith("/pulls/1124"):
            return {"merged": False}
        return None

    result = {"outcome": outcome, "retry_at": "", "title": "", "evidence": "evidence"}
    added = []
    with mock.patch.object(repair_worker, "api", api), \
            mock.patch.object(repair_worker, "label", lambda n, name, add: added.append((name, add))), \
            mock.patch.object(repair_worker, "proposal", lambda *a: (result, None, None)):
        done = repair_worker.process(types.SimpleNamespace(root=None, user=None, codex=None, retry_at=None),
                                     stage, {"number": 1124})
    dispatches = [args for path, args in calls if path.endswith("/dispatches")]
    return done, added, dispatches


class PolicyBlockTest(unittest.TestCase):
    """A Codex policy block hands the item to Claude unless Claude already
    failed on it (#1124: Codex's cyber-policy refusal left it with no repair)."""

    def test_policy_block_dispatches_claude(self):
        done, added, dispatches = run_process(["claude-fix", "codex-repair"])
        self.assertTrue(done)
        self.assertEqual(len(dispatches), 1)
        self.assertIn("inputs[provider]=claude", dispatches[0])
        self.assertIn(("codex-unavailable", True), added)
        self.assertIn(("codex-repair", False), added)
        self.assertNotIn(("repair-needs-attention", True), added)

    def test_policy_block_after_claude_failed_needs_attention(self):
        done, added, dispatches = run_process(["claude-fix", "codex-repair", "claude-unavailable"])
        self.assertTrue(done)
        self.assertEqual(dispatches, [])
        self.assertIn(("repair-needs-attention", True), added)

    def test_conformance_policy_block_dispatches_the_conformance_stage(self):
        _, _, dispatches = run_process(["codex-conformance"], stage="conformance")
        self.assertIn("inputs[stage]=conformance", dispatches[0])


class ExplainedOutcomeTest(unittest.TestCase):
    """A repair that finds the cause shared with a named issue or PR (the repair
    prompt's `duplicate`) marks the issue explained, so the fuzz reporter stops
    commenting on its signature; it does not ask a maintainer to decide."""

    def test_repair_duplicate_marks_the_issue_explained(self):
        done, added, _ = run_process(["claude-fix", "codex-repair"], outcome="duplicate")
        self.assertTrue(done)
        self.assertIn(("fuzz-explained", True), added)
        self.assertNotIn(("repair-needs-attention", True), added)

    def test_unresolved_still_needs_attention(self):
        _, added, _ = run_process(["claude-fix", "codex-repair"], outcome="unresolved")
        self.assertIn(("repair-needs-attention", True), added)
        self.assertNotIn(("fuzz-explained", True), added)

    def test_duplicate_outside_the_repair_prompt_is_not_explained(self):
        # Only .github/repair-prompts/repair.md defines `duplicate`.
        _, added, _ = run_process(["alarm"], stage="investigation", outcome="duplicate")
        self.assertIn(("repair-needs-attention", True), added)
        self.assertNotIn(("fuzz-explained", True), added)


class CompanionHandoffTest(unittest.TestCase):
    def test_merged_repair_with_any_existing_companion_bypasses_test_generation(self):
        for state in ("open", "closed"):
            with self.subTest(state=state):
                responses = {
                    f"repos/{repair_worker.BARN}/issues/1219/comments": [],
                    f"repos/{repair_worker.BARN}/pulls/1219": {"merged": True},
                    f"repos/{repair_worker.SUITE}/pulls?state=all&head=MongooseMoo:barn-fix/pr-1219&base=main": [
                        {"number": 301, "state": state},
                    ],
                }
                with mock.patch.object(repair_worker, "api", side_effect=lambda path: responses[
                        path.split("?")[0] if "/comments" in path else path
                ]) as api, \
                        mock.patch.object(repair_worker, "label") as label, \
                        mock.patch.object(repair_worker, "finish_companion", return_value="Finished") as finish, \
                        mock.patch.object(repair_worker, "proposal") as proposal:
                    self.assertTrue(repair_worker.process(None, "conformance", {"number": 1219}))
                finish.assert_called_once_with(api, 1219)
                proposal.assert_not_called()
                label.assert_called_once_with(1219, "codex-running", True)


class ManagedProofTest(unittest.TestCase):
    DISPATCH = f"repos/{repair_worker.BARN}/actions/workflows/repair-proof.yml/dispatches"
    RUN = f"repos/{repair_worker.BARN}/actions/runs/42"

    def test_polling_uses_a_fresh_token_without_dispatching_again(self):
        requests = []
        publisher = mock.Mock()
        publisher.get.side_effect = ("first", "first", "renewed", "renewed")
        with tempfile.TemporaryDirectory() as directory, \
                mock.patch.object(repair_worker, "PUBLISHER_TOKEN", publisher), \
                mock.patch.object(repair_worker.time, "sleep"), \
                mock.patch.object(repair_worker.subprocess, "run") as subprocess_run:
            destination = Path(directory)
            evidence = destination / "conformance-evidence.json"
            replies = iter(({"workflow_run_id": 42}, {"status": "queued"}, {"status": "completed", "conclusion": "success"}))

            def reply(command, **kwargs):
                requests.append((command[1:3], kwargs["env"]["GH_TOKEN"], kwargs["timeout"]))
                if command[1:3] == ("run", "download"):
                    self.assertEqual(command[3], "42")
                    evidence.write_text("{}", encoding="utf-8")
                    return types.SimpleNamespace(stdout="")
                self.assertEqual(command[1], "api")
                return types.SimpleNamespace(stdout=json.dumps(next(replies)))

            subprocess_run.side_effect = reply
            self.assertEqual(repair_worker.managed_proof(1216, "barn-head", "suite-head", destination), evidence)
        self.assertEqual(requests, [
            (("api", self.DISPATCH), "first", 120),
            (("api", self.RUN), "first", 120),
            (("api", self.RUN), "renewed", 120),
            (("run", "download"), "renewed", 120),
        ])

    def test_unsuccessful_terminal_run_preserves_the_reason_without_downloading(self):
        with mock.patch.object(repair_worker, "api", side_effect=(
                {"workflow_run_id": 42}, {"status": "completed", "conclusion": "cancelled"},
        )) as api, mock.patch.object(repair_worker, "run") as run:
            with self.assertRaisesRegex(ValueError, "run 42 completed with cancelled"):
                repair_worker.managed_proof(1216, "barn-head", "suite-head", Path("."))
        self.assertEqual([call.args[0] for call in api.call_args_list], [self.DISPATCH, self.RUN])
        run.assert_not_called()

    def test_poll_deadline_preserves_the_pending_state_without_dispatching_again(self):
        with mock.patch.object(repair_worker, "api", side_effect=(
                {"workflow_run_id": 42}, {"status": "queued"},
        )) as api, mock.patch.object(repair_worker.time, "monotonic", side_effect=(0, 7200)), \
                mock.patch.object(repair_worker, "run") as run:
            with self.assertRaisesRegex(ValueError, "run 42 was still queued after two hours"):
                repair_worker.managed_proof(1216, "barn-head", "suite-head", Path("."))
        self.assertEqual([call.args[0] for call in api.call_args_list], [self.DISPATCH, self.RUN])
        run.assert_not_called()


class QueueRepairTest(unittest.TestCase):
    PR = {"number": 1216, "head": {"sha": "barn-head", "ref": "codex/issue-1144"}, "node_id": "PR1216"}
    ARGS = types.SimpleNamespace(root=Path("."), user="barn-codex", codex="codex")

    def test_managed_proof_is_used_before_required_checks_enable_exact_enqueue(self):
        commands = []

        def run(*args, **kwargs):
            commands.append(args)
            if "--conformance-evidence" not in args:
                raise subprocess.CalledProcessError(1, args)

        with mock.patch.object(repair_worker, "clone"), \
                mock.patch.object(repair_worker, "git", side_effect=("", "barn-head", "barn-base", "1")), \
                mock.patch.object(repair_worker, "run", run), \
                mock.patch.object(repair_worker, "api", side_effect=(
                    {"head": {"sha": "suite-head"}},
                    {"data": {"enqueuePullRequest": {"mergeQueueEntry": {"id": "queue-entry"}}}},
                )) as api, \
                mock.patch.object(repair_worker, "managed_proof", return_value=Path("evidence.json")) as proof, \
                mock.patch.object(repair_worker, "wait_for_repair_checks", return_value="ready") as wait:
            self.assertTrue(repair_worker.queue_repair(self.ARGS, self.PR, 294))
            self.assertEqual(proof.call_args.args[:3], (1216, "barn-head", "suite-head"))
            self.assertEqual(commands[1][2:], ("--base", "barn-base", "--head", "barn-head",
                                               "--suite-head", "suite-head", "--conformance-evidence", "evidence.json"))
            wait.assert_called_once_with(api, 1216, "barn-head", "suite-head")
            enqueue = api.call_args.args
            self.assertIn("head=barn-head", enqueue)
            self.assertIn("enqueuePullRequest", enqueue[2])

    def test_a_moved_head_is_not_proved_or_enqueued(self):
        with mock.patch.object(repair_worker, "clone"), \
                mock.patch.object(repair_worker, "git", side_effect=("", "different-head")), \
                mock.patch.object(repair_worker, "managed_proof") as proof, \
                mock.patch.object(repair_worker, "api") as api:
            self.assertFalse(repair_worker.queue_repair(self.ARGS, self.PR, 294))
            proof.assert_not_called()
            api.assert_not_called()

    URLS = ["https://github.com/MongooseMoo/barn/actions/runs/45/job/150672363135"]

    def send_back(self, branch="codex/issue-1144", commits="1", outcome="patch"):
        """queue_repair on a PR whose required checks failed; returns (verdict, calls)."""
        pr = dict(self.PR, head=dict(self.PR["head"], ref=branch))
        calls = {"api": [], "run": [], "labels": [], "open_pr": [], "proposal": []}

        def api(path, *args):
            calls["api"].append((path, args))
            if path.startswith(f"repos/{repair_worker.SUITE}/pulls?"):
                return [{"number": 301}]
            return None

        def run(*args, **kwargs):
            calls["run"].append(args)
            if args[:3] == ("gh", "run", "view"):
                return "".join(f"log line {n}\n" for n in range(300))
            return ""

        def proposal(root, stage, number, report, user, codex):
            calls["proposal"].append((stage, number, report))
            return {"outcome": outcome, "title": "Fix it", "evidence": "Checked"}, "diff", "barn-head"

        def open_pr(*args, **kwargs):
            calls["open_pr"].append((args, kwargs))
            return 1216

        with mock.patch.object(repair_worker, "clone"), \
                mock.patch.object(repair_worker, "git", side_effect=("", "barn-head", "barn-base", commits)), \
                mock.patch.object(repair_worker, "run", run), \
                mock.patch.object(repair_worker, "api", api), \
                mock.patch.object(repair_worker, "label", lambda n, name, add: calls["labels"].append((n, name, add))), \
                mock.patch.object(repair_worker, "proposal", proposal), \
                mock.patch.object(repair_worker, "open_pr", open_pr), \
                mock.patch.object(repair_worker, "wait_for_repair_checks",
                                  side_effect=repair_worker.ChecksFailed("Repair #1216: required checks failed", self.URLS)):
            verdict = repair_worker.queue_repair(self.ARGS, pr)
        return verdict, calls

    def test_failed_checks_on_a_codex_branch_go_back_to_codex_on_the_same_branch(self):
        verdict, calls = self.send_back()
        self.assertEqual(verdict, repair_worker.SENT_BACK)
        self.assertIn(("gh", "run", "view", "45", "--repo", repair_worker.BARN, "--job", "150672363135",
                       "--log-failed"), calls["run"])
        [(stage, number, report)] = calls["proposal"]
        self.assertEqual((stage, number), ("repair-checks", 1216))
        self.assertEqual(report["failed_checks"], self.URLS)
        self.assertIn("log line 299", report["failed_log"])
        self.assertNotIn("log line 99\n", report["failed_log"])
        [(args, kwargs)] = calls["open_pr"]
        self.assertEqual(args[:2], (repair_worker.BARN, "codex/issue-1144"))
        self.assertEqual(kwargs, {"expected": "barn-head", "follow_up": True})
        writes = [(path, args) for path, args in calls["api"] if "-X" in args]
        self.assertIn((f"repos/{repair_worker.SUITE}/pulls/301", ("-X", "PATCH", "-f", "state=closed")), writes)
        self.assertIn((f"repos/{repair_worker.SUITE}/git/refs/heads/barn-fix/pr-1216", ("-X", "DELETE", "--silent")),
                      writes)
        self.assertIn((1216, "codex-conformance", True), calls["labels"])

    def test_failed_checks_on_a_claude_branch_park_as_before(self):
        verdict, calls = self.send_back(branch="claude/issue-1144")
        self.assertFalse(verdict)
        self.assertEqual(calls["proposal"], [])
        self.assertEqual(calls["api"], [])

    def test_failed_checks_after_three_follow_ups_comment_once_and_park(self):
        verdict, calls = self.send_back(commits="4")
        self.assertFalse(verdict)
        self.assertEqual(calls["proposal"], [])
        [(path, args)] = [(path, args) for path, args in calls["api"] if "-X" in args]
        self.assertEqual(path, f"repos/{repair_worker.BARN}/issues/1216/comments")
        body = args[-1]
        self.assertIn(self.URLS[0], body)
        self.assertIn("log line 299", body)

    def test_a_follow_up_codex_could_not_fix_parks_without_pushing(self):
        verdict, calls = self.send_back(outcome="unresolved")
        self.assertFalse(verdict)
        self.assertEqual(calls["open_pr"], [])
        self.assertEqual(calls["labels"], [])


class SendBackProcessTest(unittest.TestCase):
    def test_a_sent_back_repair_keeps_its_conformance_request(self):
        pr = {"merged": False, "head": {"sha": "head"}, "merge_commit_sha": None}
        result = {"outcome": "test", "title": "t", "evidence": "e"}
        labels = []
        with mock.patch.object(repair_worker, "api", side_effect=lambda path, *a: pr if path.endswith("/pulls/1216") else []), \
                mock.patch.object(repair_worker, "label", lambda n, name, add: labels.append((n, name, add))), \
                mock.patch.object(repair_worker, "proposal", return_value=(result, "diff", "head")), \
                mock.patch.object(repair_worker, "open_pr", return_value=301), \
                mock.patch.object(repair_worker, "queue_repair", return_value=repair_worker.SENT_BACK):
            done = repair_worker.process(types.SimpleNamespace(root=None, user=None, codex=None, retry_at=0),
                                         "conformance", {"number": 1216})
        self.assertFalse(done)
        self.assertNotIn((1216, "needs-decision", True), labels)


class FailureMessageTest(unittest.TestCase):
    def test_a_failed_command_logs_its_command_and_reason_but_not_its_body(self):
        error = subprocess.CalledProcessError(1, ("gh", "api", "repos/x/labels", "-f", "body=long"),
                                              stderr="HTTP 404: Not Found\n")
        with tempfile.TemporaryDirectory() as directory:
            publisher = Path(directory) / "app.json"
            publisher.write_text("{}", encoding="utf-8")
            with mock.patch.object(sys, "argv", ["repair_worker.py", "--publisher", str(publisher)]), \
                    mock.patch.object(repair_worker.os, "geteuid", return_value=0, create=True), \
                    mock.patch.object(repair_worker, "PublisherToken"), \
                    mock.patch.object(repair_worker, "cycle", side_effect=error), \
                    mock.patch("builtins.print") as printed:
                self.assertEqual(repair_worker.main(), 1)
        [line] = [call.args[0] for call in printed.call_args_list]
        self.assertIn("gh api repos/x/labels exited 1: HTTP 404: Not Found", line)
        self.assertNotIn("body=long", line)

    def test_the_last_three_stderr_lines_are_kept(self):
        error = subprocess.CalledProcessError(1, ("git", "push"), stderr="a\nb\nc\nd\n")
        self.assertEqual(repair_worker.failure_message(error), "git push exited 1: b | c | d")


CODEX = "/usr/local/libexec/barn-codex/codex"
ARTIFACT_BODY = ("Target: ./scripts/ToastDifferential\n\n"
                 "Failing inputs: https://github.com/MongooseMoo/barn/actions/runs/45489928135/artifacts/14978085918"
                 " (retained for 30 days).")
RECORD_BODY = ARTIFACT_BODY + ("\n\nExact failing record abc: 3 bytes, sha256 00. Decode this block with base64 -d"
                               " into x and check its sha256:\n```base64\nYWJj\n```")


class ProposalHarness:
    """Stands in for git, gh, Codex and the red/green script around proposal()."""

    def __init__(self, verdicts, red_failures=0, download_error=None):
        self.verdicts = list(verdicts)
        self.red_failures = red_failures
        self.download_error = download_error
        self.calls = []
        self.findings = []

    def run(self, *args, cwd=None, user=None, data=None, timeout=120, cache=None):
        self.calls.append((args, data))
        if args[0] == CODEX:
            output = Path(args[args.index("--output-last-message") + 1])
            self.findings.append(json.loads((output.parent / "finding.json").read_text(encoding="utf-8")))
            output.write_text(json.dumps(self.verdicts.pop(0)), encoding="utf-8")
            return '{"type":"thread.started","thread_id":"thread-1"}\n{"type":"turn.started"}\n'
        if args[0] == "/usr/bin/cat":
            return Path(args[1]).read_text(encoding="utf-8")
        if args[:3] == ("gh", "run", "download"):
            if self.download_error:
                raise subprocess.CalledProcessError(1, args, stderr=self.download_error)
            Path(args[args.index("--dir") + 1]).mkdir()
            return ""
        if args[1:2] == ("scripts/fuzz_red_green.py",):
            if self.red_failures:
                self.red_failures -= 1
                raise subprocess.CalledProcessError(1, args, output="FAIL vm/testdata/fuzz/F/x: passes on the base commit\n",
                                                    stderr="")
            return "ok  vm/testdata/fuzz/F/x: fails on the base\n"
        return ""

    def git(self, directory, *args, user=None, data=None):
        self.calls.append((("git",) + args, data))
        if args[0] in {"rev-parse", "merge-base"}:
            return "base-sha\n"
        if args[0] == "diff":
            return "diff --git a/x b/x\n"
        return ""

    def proposal(self, body, stage="repair"):
        with tempfile.TemporaryDirectory() as home, \
                mock.patch.object(repair_worker.pwd, "getpwnam",
                                  return_value=types.SimpleNamespace(pw_dir=home, pw_uid=0, pw_gid=0)), \
                mock.patch.object(repair_worker.os, "chown"), \
                mock.patch.object(repair_worker.os, "fchown"), \
                mock.patch.object(repair_worker, "clone"), \
                mock.patch.object(repair_worker, "git", self.git), \
                mock.patch.object(repair_worker, "run", self.run):
            return repair_worker.proposal(Path(__file__).resolve().parents[1], stage, 1144,
                                          {"item": {"number": 1144, "body": body}}, "barn-codex", CODEX)

    def codex_calls(self):
        return [(args, data) for args, data in self.calls if args[0] == CODEX]


PATCH = {"outcome": "patch", "title": "Fix", "evidence": "Proved"}


class ArtifactTest(unittest.TestCase):
    def test_the_worker_downloads_an_artifact_only_issue_before_codex_starts(self):
        harness = ProposalHarness([PATCH])
        harness.proposal(ARTIFACT_BODY)
        downloads = [args for args, _ in harness.calls if args[:3] == ("gh", "run", "download")]
        [download] = downloads
        self.assertEqual(download[:8], ("gh", "run", "download", "45489928135", "--repo", repair_worker.BARN,
                                        "--name", "fuzz-failure-ToastDifferential"))
        self.assertTrue(download[9].endswith("artifact"))
        self.assertLess(harness.calls.index((download, None)),
                        harness.calls.index(harness.codex_calls()[0]))
        self.assertEqual(harness.findings[0]["artifact"], "../artifact/")

    def test_an_issue_with_the_exact_record_needs_no_download(self):
        harness = ProposalHarness([PATCH])
        harness.proposal(RECORD_BODY)
        self.assertFalse([args for args, _ in harness.calls if args[:2] == ("gh", "run")])
        self.assertNotIn("artifact", harness.findings[0])

    def test_an_expired_artifact_is_recorded_and_codex_still_runs(self):
        harness = ProposalHarness([PATCH], download_error="no valid artifacts found to download\n")
        harness.proposal(ARTIFACT_BODY)
        self.assertEqual(harness.findings[0]["artifact"], "unavailable: no valid artifacts found to download")

    def test_codex_runs_without_the_chatgpt_connectors(self):
        harness = ProposalHarness([PATCH])
        harness.proposal(RECORD_BODY)
        args, _ = harness.codex_calls()[0]
        position = args.index("--disable")
        self.assertEqual(args[position + 1], "apps")
        self.assertLess(position, args.index("exec"))


class RedGreenTest(unittest.TestCase):
    def test_a_rejected_change_goes_back_to_the_same_codex_session(self):
        second = dict(PATCH, title="Fix with a failing input")
        harness = ProposalHarness([PATCH, second], red_failures=1)
        result, patch, baseline = harness.proposal(RECORD_BODY)
        self.assertEqual(result, second)
        self.assertTrue(patch)
        first, resumed = harness.codex_calls()
        args, data = resumed
        self.assertEqual(args[args.index("exec"):args.index("exec") + 2], ("exec", "resume"))
        self.assertEqual(args[-2:], ("thread-1", "-"))
        self.assertIn("--disable", args)
        self.assertIn("passes on the base commit", data)
        red_green = [args for args, _ in harness.calls if args[1:2] == ("scripts/fuzz_red_green.py",)]
        self.assertEqual(red_green, [("python3", "scripts/fuzz_red_green.py", "--base", "base-sha")] * 2)

    def test_a_change_still_rejected_after_two_rounds_is_unresolved(self):
        harness = ProposalHarness([PATCH, PATCH, PATCH], red_failures=3)
        result, patch, _ = harness.proposal(RECORD_BODY)
        self.assertEqual(result["outcome"], "unresolved")
        self.assertIn("passes on the base commit", result["evidence"])
        self.assertEqual(patch, "")
        self.assertEqual(len(harness.codex_calls()), 3)

    def test_an_accepted_change_is_committed_before_the_check(self):
        harness = ProposalHarness([PATCH])
        result, patch, _ = harness.proposal(RECORD_BODY)
        self.assertEqual(result, PATCH)
        self.assertEqual(len(harness.codex_calls()), 1)
        commands = [args for args, _ in harness.calls]
        commit = next(i for i, args in enumerate(commands) if args[:1] == ("git",) and "commit" in args)
        check = next(i for i, args in enumerate(commands) if args[1:2] == ("scripts/fuzz_red_green.py",))
        self.assertLess(commit, check)


if __name__ == "__main__":
    unittest.main()
