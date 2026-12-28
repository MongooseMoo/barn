import contextlib
import io
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

import rank_workload_time as rank

# Stands in for the go command: "building" writes a program that records its
# settings and prints the harness's result lines.
GO = r"""
import os, sys
if "env" in sys.argv:
    import json
    print(json.dumps({"GOROOT": os.environ["TEST_GOROOT"], "GOMODCACHE": os.environ["TEST_GOROOT"] + "-cache"}))
    sys.exit()
target = sys.argv[sys.argv.index("-o") + 1]
with open(target, "w") as f:
    f.write("tagged" if "opprofile" in sys.argv else "plain")
"""

HARNESS = r"""
import os, sys
failed = os.environ.get("TEST_FAILED", "0") if os.environ.get("BARN_MONGOOSE_OPPROFILE") else "0"
print("a player's name")
for level in ("1", "16"):
    print(f"players={level} goodput=70/s failed={failed} uncaught=0 abort=0.00% elided=0 p50=1.00ms p99=2.00ms p999=3.00ms")
sys.exit(failed != "0")
"""


class RankWorkloadTimeTest(unittest.TestCase):
    def setUp(self):
        scratch = tempfile.TemporaryDirectory()
        self.addCleanup(scratch.cleanup)
        self.dir = Path(scratch.name).resolve()
        self.out = self.dir / "out"
        for name in ("world.db", "sound.sqlite"):
            (self.dir / name).write_text("x")
        os.utime(self.dir / "world.db", (86400, 86400))
        self.goroot = self.dir / "go"
        (self.goroot / "src" / "time").mkdir(parents=True)
        (self.goroot / "src" / "time" / "time.go").write_text("func Now() Time {\n" + rank.NOW + "}\n")
        self.ran = []

    def fake(self, command, **options):
        """Run the stand-in for the program the script would start."""
        self.ran.append((command, options.get("env")))
        if Path(command[0]).name == "go":
            source, args = GO, command[1:]
        elif "barn_hotspots" in command[0]:
            source, args = "print('ranked')", command[1:]
        else:
            source, args = HARNESS, command[1:]
        return self.real([sys.executable, "-c", source, *args], **options)

    def main(self, *extra, env=None):
        self.real = rank.subprocess.run
        argv = ["rank", "--db", str(self.dir / "world.db"), "--sound-db", str(self.dir / "sound.sqlite"),
                "--out", str(self.out), *extra]
        shown = io.StringIO()
        with mock.patch.object(sys, "argv", argv), mock.patch.dict(rank.os.environ, {"TEST_GOROOT": str(self.goroot), **(env or {})}), \
                mock.patch.object(rank.subprocess, "run", self.fake), \
                contextlib.redirect_stdout(shown), contextlib.redirect_stderr(shown):
            try:
                rank.main()
                return None, shown.getvalue()
            except SystemExit as stop:
                return stop.code, shown.getvalue()

    def harness_runs(self):
        return [(command, env) for command, env in self.ran if "-test.run" in command]

    def test_runs_plain_then_tagged_then_count_and_ranks_each_level(self):
        stop, shown = self.main(env={"BARN_MONGOOSE_OPCOUNT": "1", "BARN_MONGOOSE_RATE": "5"})
        self.assertIsNone(stop, shown)
        runs = self.harness_runs()
        self.assertEqual([Path(command[0]).name for command, _ in runs], ["engine.test"] + ["engine-op.test"] * 3)
        self.assertEqual([Path(env.get("BARN_MONGOOSE_OPPROFILE", "none")).name for _, env in runs], ["none", "op1", "op2", "count"])
        self.assertEqual([env.get("BARN_MONGOOSE_OPCOUNT") for _, env in runs], [None, None, None, "1"])
        for _, env in runs:
            self.assertEqual(env["BARN_MONGOOSE_MEASURE"], "30s")
            self.assertNotIn("BARN_MONGOOSE_RATE", env)
        save = "save: world.db, modified 1970-01-02 00:00:00 UTC; clock starts at 1970-01-02 00:00:00 UTC (86400)"
        self.assertIn(save, shown)
        self.assertIn("op1: players=16 goodput=70/s failed=0", shown)
        self.assertNotIn("a player's name", shown)
        self.assertEqual(self.ran[-1][0][1:], ["--counts", str(self.out / "count-players16.programs.jsonl"),
                                               str(self.out / "op1-players16"), str(self.out / "op2-players16")])
        for level in rank.LEVELS:
            self.assertEqual((self.out / f"ranking-players{level}.txt").read_text().splitlines(), [save, "ranked"])

    def test_stops_at_a_run_with_failed_commands(self):
        stop, shown = self.main(env={"TEST_FAILED": "7"})
        self.assertIn("op1 run failed: 7 commands failed at 1 players, 7 commands failed at 16 players", stop)
        self.assertIn("op1: players=16 goodput=70/s failed=7", shown)
        self.assertEqual(len(self.harness_runs()), 2)
        self.assertEqual(list(self.out.glob("ranking-*")), [])

    def test_a_missing_level_or_a_failed_exit_is_a_problem(self):
        good = {"failed": 0}
        self.assertIsNone(rank.problem(0, {"1": good, "16": good}))
        self.assertEqual(rank.problem(0, {"1": good}), "no result for 16 players")
        self.assertEqual(rank.problem(1, {"1": good, "16": good}), "the harness exited with 1")

    def test_clock_start_can_be_given(self):
        _, shown = self.main("--clock-start", "1000000000")
        self.assertIn("clock starts at 2001-09-09 01:46:40 UTC (1000000000)", shown)
        builds = [command for command, _ in self.ran if command[1:3] == ["test", "-c"]]
        self.assertEqual([command[3] for command in builds], [f"-overlay={self.out / 'clock' / 'overlay.json'}"] * 2)

    def test_an_unknown_time_package_is_refused(self):
        (self.goroot / "src" / "time" / "time.go").write_text("package time\n")
        stop, _ = self.main()
        self.assertIn("cannot set the clock", stop)
        self.assertEqual(self.harness_runs(), [])

    @unittest.skipUnless(shutil.which("go"), "needs Go")
    def test_a_built_program_starts_at_the_given_time(self):
        go, env, overlay = rank.clock_build(1000000000, self.dir)
        source, program = self.dir / "main.go", self.dir / "clock.exe"
        source.write_text("""package main

import (
	"fmt"
	"time"
)

func main() {
	start := time.Now()
	time.Sleep(20 * time.Millisecond)
	fmt.Println(start.Unix(), time.Since(start) >= 20*time.Millisecond, time.Since(start) < time.Minute)
}
""")
        subprocess.run([go, "build", overlay, "-o", str(program), str(source)], cwd=rank.ROOT, env=env, check=True)
        shown = subprocess.run([str(program)], check=True, stdout=subprocess.PIPE, text=True).stdout.split()
        self.assertIn(int(shown[0]) - 1000000000, range(5))
        self.assertEqual(shown[1:], ["true", "true"])

    def test_refuses_an_existing_output_folder(self):
        self.out.mkdir()
        stop, shown = self.main()
        self.assertEqual(stop, 2)
        self.assertIn("already exists", shown)
        self.assertEqual(self.ran, [])


if __name__ == "__main__":
    unittest.main()
