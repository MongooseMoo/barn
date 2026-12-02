import unittest
from datetime import datetime, timezone

from merge_queue import problems, superseded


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


if __name__ == "__main__":
    unittest.main()
