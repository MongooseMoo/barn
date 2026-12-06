import contextlib
import io
import unittest
from unittest import mock

import goodput_admission as admission


REPO = "owner/barn"
SHA = "a" * 40
NEXT = "b" * 40


def master(sha=SHA, queued=0):
    return {"data": {"repository": {
        "defaultBranchRef": {"name": "master", "target": {"oid": sha}},
        "mergeQueue": {"entries": {"totalCount": queued}},
    }}}


class AdmissionTest(unittest.TestCase):
    def test_clean_queue_returns_confirmed_master(self):
        idle_runs = [{"total_count": 0}] * len(admission.UNFINISHED)
        with mock.patch.object(admission, "api", side_effect=[master(), *idle_runs, master()]) as api:
            self.assertEqual(admission.admit(REPO, SHA), SHA)
        self.assertEqual([call.args[0] for call in api.call_args_list], [
            "graphql",
            *(f"repos/{REPO}/actions/runs?event=merge_group&status={status}&per_page=1"
              for status in ("requested", "waiting", "pending", "queued", "in_progress")),
            "graphql",
        ])

    def test_pending_entry_blocks_before_any_actions_run_exists(self):
        with mock.patch.object(admission, "api", return_value=master(queued=1)) as api:
            self.assertIsNone(admission.admit(REPO))
            self.assertEqual(api.call_count, 1)

    def test_each_unfinished_run_status_blocks_with_no_queue_entries(self):
        for index, status in enumerate(admission.UNFINISHED):
            with self.subTest(status=status):
                runs = [{"total_count": 0}] * index + [{"total_count": 1}]
                with mock.patch.object(admission, "api", side_effect=[master(), *runs]):
                    self.assertIsNone(admission.admit(REPO))

    def test_master_change_or_new_queue_entry_before_handoff_blocks(self):
        idle_runs = [{"total_count": 0}] * len(admission.UNFINISHED)
        for final in (master(sha=NEXT), master(queued=1)):
            with self.subTest(final=final):
                with mock.patch.object(admission, "api", side_effect=[master(), *idle_runs, final]):
                    self.assertIsNone(admission.admit(REPO, SHA))

    def test_worker_refuses_stale_master(self):
        with mock.patch.object(admission, "api", return_value=master(sha=NEXT)) as api:
            self.assertIsNone(admission.admit(REPO, SHA))
            self.assertEqual(api.call_count, 1)

    def test_incomplete_api_result_fails_closed(self):
        absent_queue = master()
        absent_queue["data"]["repository"]["mergeQueue"] = None
        for responses in ([{}], [{"errors": ["denied"]}], [absent_queue],
                          [master(), {}], [master(), {"total_count": False}]):
            with self.subTest(responses=responses):
                with mock.patch.object(admission, "api", side_effect=responses):
                    with mock.patch("sys.argv", ["goodput_admission.py", "--repo", REPO]):
                        with self.assertRaisesRegex(SystemExit, "could not verify idle state"):
                            admission.main()

    def test_worker_defers_immediately_on_load(self):
        args = ["goodput_admission.py", "--repo", REPO, "--load-limit", "8"]
        with mock.patch("sys.argv", args), mock.patch("builtins.open", mock.mock_open(read_data="8.00")):
            with mock.patch.object(admission, "api") as api, mock.patch.object(admission.time, "sleep") as sleep:
                with contextlib.redirect_stderr(io.StringIO()) as stderr:
                    admission.main()
                self.assertIn("deferring", stderr.getvalue())
                api.assert_not_called()
                sleep.assert_not_called()

    def test_hosted_wait_selects_latest_commit_after_queue_drains(self):
        args = ["goodput_admission.py", "--repo", REPO, "--wait-minutes", "30"]
        with mock.patch("sys.argv", args), mock.patch.object(admission, "admit", side_effect=[None, NEXT]):
            with mock.patch.object(admission.time, "sleep") as sleep, contextlib.redirect_stdout(io.StringIO()) as stdout:
                admission.main()
                sleep.assert_called_once_with(30)
                self.assertEqual(stdout.getvalue().strip(), NEXT)


if __name__ == "__main__":
    unittest.main()
