from argparse import Namespace
import json
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parent))
import bench_goodput as bench  # noqa: E402
from test_goodput_series import output  # noqa: E402


class ComparisonTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.db = self.root / "world"
        self.db.write_bytes(b"fixture")
        self.out = self.root / "out"
        config = dict(levels=["1", "16"], runs=2, builds={"base": {}, "head": {}},
                      hashes=[bench.digest(self.db)] * 2, settings={})
        (self.root / "config.json").write_text(json.dumps(config))

    @patch("bench_goodput.sys.platform", "linux")
    @patch("bench_goodput.subprocess.check_output")
    def test_wsl_reads_windows_and_linux_worktrees(self, read):
        for location, git in (("C:/barn/.git/worktrees/base", "git.exe"), ("/home/barn/.git/worktrees/base", "git")):
            (self.root / ".git").write_text("gitdir: " + location)
            read.side_effect = ["revision\n", b""]
            self.assertEqual(bench.revision(self.root), "revision")
            read.assert_any_call([git, "rev-parse", "HEAD"], cwd=self.root, text=True)
            read.assert_called_with([git, "status", "--porcelain", "--untracked-files=normal"], cwd=self.root)

    @patch("bench_goodput.subprocess.check_output")
    def test_revision_marks_local_changes(self, read):
        for change in (b" M engine/mongoose_real_bench_test.go\n", b"M  engine/runtime.go\n", b"?? engine/new.go\n"):
            read.side_effect = ["revision\n", change]
            self.assertEqual(bench.revision(self.root), "revision-dirty")

    def test_series_defaults_and_diagnostic_override(self):
        normal = Namespace(runs=None, levels=None, diagnose=False)
        pins, defaults = bench.series(normal)
        self.assertGreater(normal.runs, 0)
        self.assertIn("16", normal.levels.split(","))
        self.assertTrue(all(pins))
        self.assertEqual(defaults["BARN_MONGOOSE_BENCH"], "1")
        self.assertNotIn("BARN_MONGOOSE_TURNS", defaults)
        probe = Namespace(runs=1, levels="16", diagnose=True)
        _, settings = bench.series(probe)
        self.assertEqual((probe.runs, probe.levels), (1, "16"))
        self.assertEqual(settings, dict(defaults, BARN_MONGOOSE_STALE_READS="1", BARN_MONGOOSE_TURNS="1"))

    def compare(self):
        return bench.run(self.root, self.root, self.db, self.db, self.out)

    @patch("bench_goodput.sample")
    def test_alternating_pairs(self, sample):
        sample.side_effect = [(0, output(rate)) for rate in (100, 120, 130, 110)]
        self.assertEqual(self.compare(), 0)
        report = json.loads((self.out / "results.json").read_text())
        self.assertEqual([r["side"] for r in report["samples"]], ["base", "head", "head", "base"])
        self.assertEqual(report["medians"]["head"]["16"]["goodput"], 125)

    @patch("bench_goodput.sample")
    def test_no_medians_on_failure_or_missing_level(self, sample):
        sample.side_effect = [(1, output()), (0, output(failed=2049)), (0, ""), (0, output())]
        self.assertEqual(self.compare(), 1)
        report = json.loads((self.out / "results.json").read_text())
        self.assertNotIn("medians", report)
        self.assertEqual([r["valid"] for r in report["samples"]], [False, False, False, True])

    @patch("bench_goodput.sample")
    def test_wrong_fixture(self, sample):
        self.db.write_bytes(b"other")
        with self.assertRaisesRegex(ValueError, "pin"):
            self.compare()
        sample.assert_not_called()


if __name__ == "__main__":
    unittest.main()
