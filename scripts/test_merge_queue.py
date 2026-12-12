from contextlib import redirect_stdout
from datetime import datetime, timezone
from io import StringIO
from subprocess import CalledProcessError, CompletedProcess
import unittest
from unittest.mock import call, patch

import merge_queue
from merge_queue import cancel_superseded, pools, problems, superseded


def run(id, event, name, branch, sha="a", created="2026-12-02T04:00:00Z"):
    return {"id": id, "event": event, "name": name, "head_branch": branch,
            "head_sha": sha, "created_at": created}


NOW = datetime(2026, 12, 2, 5, 0, tzinfo=timezone.utc)


class SupersededTest(unittest.TestCase):
    def test_keeps_newest_push_run_per_workflow(self):
        old = run(1, "push", "Toast check", "master", created="2026-12-02T03:00:00Z")
        new = run(2, "push", "Toast check", "master", created="2026-12-02T04:00:00Z")
        other = run(3, "push", "Native checkpoint census", "master", created="2026-12-02T03:00:00Z")
        self.assertEqual([old], superseded([old, new, other], {}))

    def test_pull_request_run_for_old_or_closed_head(self):
        current = run(1, "pull_request", "Toast reads", "fix/a", sha="new")
        old = run(2, "pull_request", "Toast reads", "fix/a", sha="old")
        closed = run(3, "pull_request", "Toast reads", "fix/gone", sha="x")
        self.assertEqual([old, closed], superseded([current, old, closed], {"fix/a": "new"}))

    def test_merge_group_and_dispatch_runs_are_left_alone(self):
        runs = [run(1, "merge_group", "CI", "gh-readonly-queue/master/pr-1"),
                run(2, "workflow_dispatch", "Fuzz", "master")]
        self.assertEqual([], superseded(runs, {}))


class JepsenCancellationTest(unittest.TestCase):
    original = dict(run(83, "pull_request", "Jepsen checkpoint", "fix/a"),
                    path=".github/workflows/jepsen.yml", run_attempt=1, status="queued")
    cancelled = {"name": "Stage run (healthy)", "status": "completed", "conclusion": "cancelled"}
    summary = {"name": "Checkpoint stage schedule and negative controls", "status": "queued"}

    def sweep(self, current=None, jobs=None, stale=True, errors=(None, None)):
        output = StringIO()
        with (patch.object(merge_queue, "collect", side_effect=[
                  {"stale": [self.original]}, {"stale": [self.original] if stale else []}]),
              patch.object(merge_queue, "request_cancellation", side_effect=errors) as request,
              patch.object(merge_queue, "gh", return_value=current or self.original),
              patch.object(merge_queue, "paged", return_value=jobs if jobs is not None else
                           [self.cancelled, self.summary]) as get_jobs,
              patch.object(merge_queue.time, "sleep") as wait, redirect_stdout(output)):
            status = merge_queue.cancel_superseded(merge_queue.REPO, "master")
        return status, [call.args[1] for call in request.call_args_list], output.getvalue(), wait, get_jobs

    def test_accepted_force_request_is_separate_from_terminal_confirmation(self):
        status, endpoints, output, wait, get_jobs = self.sweep()
        self.assertEqual(0, status)
        self.assertEqual(["cancel", "force-cancel"], endpoints)
        wait.assert_called_once_with(300)
        get_jobs.assert_called_once_with(
            "repos/MongooseMoo/barn/actions/runs/83/attempts/1/jobs", "jobs")
        self.assertIn("83: force-cancellation request accepted", output)
        self.assertNotIn("completed/cancelled", output)

    def test_completed_or_current_or_new_attempt_cannot_force_cancel(self):
        for current, stale in [
            (dict(self.original, status="completed", conclusion="cancelled"), True),
            (self.original, False),
            (dict(self.original, run_attempt=2), True),
            (dict(self.original, status="in_progress"), True),
        ]:
            with self.subTest(current=current, stale=stale):
                _, endpoints, output, _, _ = self.sweep(current=current, stale=stale)
                self.assertEqual(["cancel"], endpoints)
                self.assertEqual(current["status"] == "completed", "completed/cancelled" in output)

    def test_missing_jobs_cleanup_running_jobs_and_no_cancelled_job_are_excluded(self):
        for jobs in [[], [self.cancelled], [self.summary],
                     [self.cancelled, dict(self.summary, status="in_progress")],
                     [self.cancelled, self.summary, {"name": "Cleanup", "status": "queued"}]]:
            with self.subTest(jobs=jobs):
                self.assertEqual(["cancel"], self.sweep(jobs=jobs)[1])

    def test_normal_rejection_never_escalates(self):
        status, endpoints, _, wait, get_jobs = self.sweep(errors=("HTTP 409",))
        self.assertEqual((1, ["cancel"]), (status, endpoints))
        wait.assert_not_called()
        get_jobs.assert_not_called()

    def test_normal_completion_conflict_rechecks_run_without_escalating(self):
        error = "gh: Cannot cancel a workflow run that is completed. (HTTP 409)"
        status, endpoints, output, wait, get_jobs = self.sweep(
            current=dict(self.original, status="completed", conclusion="success"), errors=(error,))
        self.assertEqual((0, ["cancel"]), (status, endpoints))
        self.assertIn("83 pull_request Jepsen checkpoint on fix/a: already completed/success", output)
        self.assertIn("accepted cancellation requests for 0 of 1", output)
        self.assertIn("GitHub confirmed 1 superseded run(s) already completed", output)
        wait.assert_not_called()
        get_jobs.assert_not_called()

    def test_unconfirmed_completion_conflict_remains_an_error(self):
        error = "gh: Cannot cancel a workflow run that is completed. (HTTP 409)"
        for current in [self.original, dict(self.original, status="in_progress"),
                        dict(self.original, status="completed", run_attempt=2)]:
            with self.subTest(current=current):
                status, endpoints, output, wait, get_jobs = self.sweep(current=current, errors=(error,))
                self.assertEqual((1, ["cancel"]), (status, endpoints))
                self.assertIn(f"failed: {error}", output)
                self.assertIn(f"run status check returned {current['status']} (attempt {current['run_attempt']})", output)
                self.assertNotIn("already completed", output)
                wait.assert_not_called()
                get_jobs.assert_not_called()

    def test_only_reviewed_queued_summary_names_are_eligible_for_each_workflow(self):
        for path, name, eligible in [
            (".github/workflows/elle.yml", "Serializable histories and negative control", True),
            (".github/workflows/ci.yml", "Cross-engine checkpoint restart", True),
            (".github/workflows/ci.yml", "MOO conformance suite", False),
            (".github/workflows/ci.yml", self.summary["name"], False),
        ]:
            with self.subTest(path=path, name=name):
                self.assertEqual(eligible, merge_queue.orphaned_summaries(
                    dict(self.original, path=path),
                    [self.cancelled, {"name": name, "status": "queued"}]))


class CancelSupersededTest(unittest.TestCase):
    def test_failed_completion_read_is_reported_and_sweep_continues(self):
        stale = [run(1, "push", "Toast check", "master"),
                 run(2, "pull_request", "Toast reads", "fix/a")]
        error = "gh: Cannot cancel a workflow run that is completed. (HTTP 409)"
        output = StringIO()
        path = "repos/owner/repo/actions/runs/1"
        with (patch("merge_queue.collect", return_value={"stale": stale}),
              patch("merge_queue.request_cancellation", side_effect=[error, None]),
              patch("merge_queue.gh", side_effect=CalledProcessError(
                  1, ("gh", "api", path), stderr="gh: Server error (HTTP 500)")) as get_run,
              redirect_stdout(output)):
            self.assertEqual(1, cancel_superseded("owner/repo", "master"))
        get_run.assert_called_once_with("api", path)
        self.assertIn(f"failed: {error}; run status check failed: gh: Server error (HTTP 500)", output.getvalue())
        self.assertIn("accepted cancellation requests for 1 of 2", output.getvalue())

    def test_reports_request_acceptance_and_failure(self):
        stale = [run(1, "push", "Toast check", "master"),
                 run(2, "pull_request", "Toast reads", "fix/a")]
        replies = [CompletedProcess([], 0, "", ""),
                   CompletedProcess([], 1, "", "gh: Conflict (HTTP 409)\n")]
        output = StringIO()
        with (patch("merge_queue.collect", return_value={"stale": stale}),
              patch("merge_queue.subprocess.run", side_effect=replies) as request,
              redirect_stdout(output)):
            self.assertEqual(1, cancel_superseded("owner/repo", "master"))

        self.assertEqual(
            [call(("gh", "api", "-X", "POST", f"repos/owner/repo/actions/runs/{run_id}/cancel", "--silent"),
                  text=True, capture_output=True) for run_id in (1, 2)],
            request.call_args_list,
        )
        self.assertEqual([
            "1 push Toast check on master: cancellation request accepted",
            "2 pull_request Toast reads on fix/a: failed: gh: Conflict (HTTP 409)",
            "GitHub accepted cancellation requests for 1 of 2 superseded queued runs",
        ], output.getvalue().splitlines())


class ProblemsTest(unittest.TestCase):
    entries = [{"state": "AWAITING_CHECKS", "pullRequest": {"number": 1641}}]

    def test_head_job_waiting_names_runners_held_by_other_work(self):
        jobs = [{"status": "queued", "created_at": "2026-12-02T04:50:00Z"}]
        runners = [{"name": "wsl-01", "status": "online", "busy": True,
                    "job": {"event": "pull_request"}},
                   {"name": "ci-02", "status": "online", "busy": True,
                    "job": {"event": "merge_group"}}]
        found = problems(self.entries, jobs, runners, [], NOW)
        self.assertEqual(["queue head has 1 job(s) waiting for a runner (held by other work: wsl-01)"], found)

    def test_just_created_job_is_not_yet_waiting(self):
        jobs = [{"status": "queued", "created_at": "2026-12-02T04:59:30Z"}]
        self.assertEqual([], problems(self.entries, jobs, [], [], NOW))

    def test_offline_runner_and_stale_runs(self):
        runners = [{"name": "ci-03", "status": "offline", "busy": False, "job": None}]
        found = problems(self.entries, [], runners, [run(1, "push", "x", "master")], NOW)
        self.assertEqual(["offline barn-merge runners: ci-03",
                          "1 superseded run(s) still queued (run cancel-superseded)"], found)


def runner(name, labels, busy=False, status="online"):
    return {"name": name, "status": status, "busy": busy,
            "labels": [{"name": label} for label in labels]}


def job(status, labels, event="pull_request", workflow="Toast reads", created="2026-12-02T04:50:00Z"):
    return {"status": status, "labels": labels, "event": event, "workflow": workflow,
            "created_at": created}


class PoolsTest(unittest.TestCase):
    def test_groups_jobs_by_labels_and_counts_able_runners(self):
        runners = [runner("wsl-01", ["self-hosted", "Linux", "X64", "barn", "pr-checkpoint"], busy=True),
                   runner("laptop-01", ["self-hosted", "Linux", "X64", "pr-checkpoint"]),
                   runner("ci-02", ["self-hosted", "Linux", "X64", "barn-merge"], busy=True)]
        jobs = [job("queued", ["self-hosted", "Linux", "X64", "pr-checkpoint"]),
                job("queued", ["self-hosted", "Linux", "X64", "pr-checkpoint"], created="2026-12-02T04:40:00Z"),
                job("in_progress", ["self-hosted", "Linux", "X64", "pr-checkpoint"]),
                job("in_progress", ["self-hosted", "Linux", "X64", "barn-merge"], event="merge_group")]
        result = {pool["labels"]: pool for pool in pools(runners, jobs)}
        checkpoint = result["pr-checkpoint"]
        self.assertEqual((2, 1, 2, 2, 1), (checkpoint["queued"], checkpoint["running"],
                                           checkpoint["runners"], checkpoint["online"], checkpoint["busy"]))
        self.assertEqual("2026-12-02T04:40:00Z", checkpoint["oldest"])
        self.assertEqual({"pull_request Toast reads": 2}, checkpoint["kinds"])
        self.assertEqual((0, 1, 1), (result["barn-merge"]["queued"], result["barn-merge"]["running"],
                                     result["barn-merge"]["runners"]))

    def test_label_case_is_ignored_and_hosted_pools_are_marked(self):
        runners = [runner("ci", ["self-hosted", "linux", "x64", "barn-merge"])]
        jobs = [job("queued", ["self-hosted", "Linux", "X64", "Barn-Merge"]), job("queued", ["ubuntu-latest"])]
        result = {pool["labels"]: pool for pool in pools(runners, jobs)}
        self.assertEqual(1, result["barn-merge"]["runners"])
        self.assertTrue(result["ubuntu-latest"]["hosted"])

    def test_queued_jobs_no_online_runner_can_take_are_a_problem(self):
        runners = [runner("new", ["barn-merge"])]
        jobs = [job("queued", ["self-hosted", "Linux", "X64", "barn-merge"])]
        found = problems([], [], [], [], NOW, pools(runners, jobs))
        self.assertEqual(["1 job(s) need labels barn-merge that no online runner carries"], found)


if __name__ == "__main__":
    unittest.main()
