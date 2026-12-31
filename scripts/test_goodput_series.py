from pathlib import Path
import sys
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent))
import datetime  # noqa: E402

from goodput_series import (LOAD_AFTER, after_close, change, findings, issue, milliseconds, point,  # noqa: E402
                            repin, run_results, same_series)

# The line engine/mongoose_real_bench_test.go logs per player level, inside go test -v output.
OUTPUT = """=== RUN   TestMongooseRealWorkload
    mongoose_real_bench_test.go:965: players=1 goodput=209/s failed=0 uncaught=0 abort=0.00% elided=3 p50=4.12ms p99=31.50ms p999=40.01ms max=44.90ms allocs/op=43000 bytes/op=5500000 GCs=4
    mongoose_real_bench_test.go:965: players=16 goodput={goodput}/s failed={failed} uncaught=1 abort=21.50% elided=9 p50=950.5us p99=412.00ms p999=600.10ms max=801.00ms allocs/op=45000 bytes/op=6000000 GCs=31
--- PASS: TestMongooseRealWorkload (71.20s)
"""

# Sixteen-player commands/s with the run-to-run noise measured on one commit (707 to 892).
NOISY = [800, 760, 892, 707, 830, 790, 850, 745, 810, 880, 770, 820]


def output(goodput=800, failed=0):
    return OUTPUT.format(goodput=goodput, failed=failed)


def points(goodputs):
    return [{"commit": f"{index:012x}" + "0" * 28,"measured_at": f"2026-11-12T{index:02d}:00:00Z", "fixture": "f",
             "levels": {"16": {"goodput": value, "p99_ms": 400.0}, "1": {"p50_ms": 4.0}}}
            for index, value in enumerate(goodputs)]


class ParseTests(unittest.TestCase):
    def test_latency_units(self):
        self.assertEqual(milliseconds("31.50ms"), 31.5)
        self.assertAlmostEqual(milliseconds("950.5us"), 0.9505)
        with self.assertRaises(ValueError):
            milliseconds("1.20s")

    def test_run_results_reads_each_level(self):
        results = run_results(output(goodput=812))
        self.assertEqual(results["1"], {"goodput": 209.0, "p50_ms": 4.12, "p99_ms": 31.5,
                                        "p999_ms": 40.01, "failed": 0, "uncaught": 0})
        self.assertEqual(results["16"]["goodput"], 812.0)
        self.assertAlmostEqual(results["16"]["p50_ms"], 0.9505)

    def test_point_is_the_median_of_the_runs(self):
        made = point([output(707), output(892), output(800)], ["1", "16"])
        self.assertEqual(made["16"]["goodput"], 800.0)
        self.assertEqual(made["16"]["goodput_runs"], [707.0, 892.0, 800.0])
        self.assertEqual(made["1"]["p50_ms"], 4.12)

    def test_delivery_and_tail_numbers_stay_with_their_level(self):
        sample = output().replace("players=16", "fork service :_head first_dispatch=2988 held_command=0 "
                                  "p99_late=28739.15ms completed=2983 killed=1 overdue=4878 oldest=34983.73ms\n"
                                  "players=16")
        made = point([sample, sample.replace("overdue=4878", "overdue=42")], ["1", "16"])
        self.assertNotIn("overdue", made["1"])
        self.assertEqual(made["16"]["overdue"], 2460)
        self.assertEqual(made["16"]["dispatched"], 2988)
        self.assertEqual(made["16"]["p999_ms"], 600.1)
        self.assertEqual(made["16"]["p999_ms_runs"], [600.1, 600.1])
        self.assertNotIn("overdue", point([sample, output()], ["16"])["16"])

    def test_sweep_service_follows_each_summary(self):
        sample = output().replace("players=16", "deferred GC sweep service=0.00us\nplayers=16")
        sample += "deferred GC sweep service=2624.79ms\n  sweep pauses count=4 stopped=3011.05ms reach=140.1us gave_up=2\n"
        made = point([sample], ["1", "16"])
        self.assertEqual(made["1"]["sweep_ms"], 0)
        self.assertEqual(made["16"]["sweep_ms"], 2624.79)
        self.assertEqual(made["16"]["sweep_stopped_ms"], 3011.05)
        self.assertAlmostEqual(made["16"]["sweep_reach_ms"], 0.1401)
        self.assertEqual(made["16"]["sweep_count"], 4)
        self.assertEqual(made["16"]["sweep_gave_up"], 2)
        self.assertNotIn("sweep_stopped_ms", made["1"])
        self.assertNotIn("sweep_ms", run_results(output())["1"])

    def test_failure_counts_are_per_level_and_preserve_unclassified_failures(self):
        text = output(failed=571).replace("players=16", "command failures quota=567 timeout=1 unsettled=1 other=2\nplayers=16")
        rows = run_results(text)
        self.assertNotIn("quota", rows["1"])
        self.assertEqual([rows["16"][k] for k in ("quota", "timeout", "unsettled", "other_failures")], [567, 1, 1, 2])

    def test_load_after_a_run_is_read_from_the_line_the_workflow_appends(self):
        self.assertEqual(LOAD_AFTER.findall(output() + "load_after=13.72\n"), ["13.72"])
        self.assertEqual(LOAD_AFTER.findall(output()), [])

    def test_point_records_uncaught_errors_without_refusing(self):
        self.assertEqual(point([output()], ["16"])["16"]["uncaught"], 1)

    def test_point_refuses_a_run_with_failed_commands(self):
        with self.assertRaisesRegex(ValueError, "run 2 at 16 players: 3 commands failed"):
            point([output(), output(failed=3)], ["1", "16"])

    def test_point_refuses_a_run_without_a_level(self):
        with self.assertRaisesRegex(ValueError, "run 1 has no result for 64 players"):
            point([output()], ["64"])


class ChangeTests(unittest.TestCase):
    def test_noise_alone_reports_nothing(self):
        self.assertIsNone(change(NOISY, -1))
        self.assertIsNone(change(NOISY + [707, 745, 760], -1))  # three low but ordinary points

    def test_a_lasting_drop_is_reported_once_three_points_show_it(self):
        dropped = [value * 0.75 for value in NOISY[:3]]
        self.assertIsNone(change(NOISY + dropped[:2], -1))
        count, was, now, shift = change(NOISY + dropped, -1)
        self.assertEqual(count, 3)
        self.assertEqual((was, now), (805.0, 600.0))
        self.assertAlmostEqual(shift, -0.2547, places=3)

    def test_the_whole_run_of_worse_points_is_found(self):
        self.assertEqual(change(NOISY + [value * 0.75 for value in NOISY[:6]], -1)[0], 6)

    def test_a_gain_reports_nothing(self):
        self.assertIsNone(change(NOISY + [value * 1.4 for value in NOISY[:4]], -1))

    def test_higher_latency_is_worse(self):
        steady = [400, 410, 395, 420, 405, 398, 415, 402, 408]
        self.assertEqual(change(steady + [520, 540, 515], +1)[0], 3)
        self.assertIsNone(change(steady + [300, 310, 305], +1))

    def test_too_little_history_reports_nothing(self):
        self.assertIsNone(change([800, 810, 790, 805, 600, 610, 590], -1))

    def test_a_lasting_five_percent_drop_reports_nothing(self):
        self.assertIsNone(change(NOISY + [value * 0.95 for value in NOISY[:8]], -1))


class FindingsTests(unittest.TestCase):
    def test_finding_names_the_commit_range(self):
        reasons = findings(points(NOISY + [600, 570, 669]))
        self.assertEqual(len(reasons), 1)
        self.assertIn("Commands per second at 16 players moved -25%", reasons[0])
        self.assertIn(f"{11:012x}...{12:012x}", reasons[0])

    def test_a_shift_between_points_of_one_commit_is_not_a_change(self):
        # Issue #829: the newest points were scheduled re-runs of the commit before them.
        series = points(NOISY + [600, 570, 669])
        for p in series[-4:]:
            p["commit"] = "cf2f49f483e4" + "0" * 28
        self.assertEqual(findings(series), [])

    def test_a_split_where_the_commit_changes_still_counts(self):
        commits = [f"c{index}" for index in range(len(NOISY) + 3)]
        self.assertEqual(change(NOISY + [600, 570, 669], -1, commits)[0], 3)
        commits[-4] = commits[-3]
        self.assertIsNone(change(NOISY + [600, 570, 669], -1, commits))

    def test_points_before_a_closed_alarm_are_left_out(self):
        series = points(NOISY)
        closed = datetime.datetime(2026, 11, 12, 5, 30, tzinfo=datetime.timezone.utc)
        self.assertEqual([p["measured_at"] for p in after_close(series, closed)][0], "2026-11-12T06:00:00Z")
        self.assertEqual(len(after_close(series, closed)), len(NOISY) - 6)
        self.assertEqual(after_close(series, None), series)

    def test_points_from_another_machine_or_fixture_are_not_compared(self):
        workstation = points([800] * 10)  # these name no runner
        cluster = [dict(p, runner="cluster-goodput-1") for p in points([300, 310, 290])]
        self.assertTrue(findings(workstation + cluster))
        self.assertEqual(same_series(workstation + cluster), cluster)
        self.assertEqual(same_series([dict(p, fixture="old") for p in cluster] + cluster), cluster)
        self.assertEqual(same_series([]), [])

    def test_steady_series_finds_nothing(self):
        self.assertEqual(findings(points(NOISY)), [])

    def test_issue_carries_the_reasons_and_label(self):
        made = issue(["reason one"], "MongooseMoo/barn", "https://example.invalid/run/1")
        self.assertEqual(made["labels"], ["goodput-alarm"])
        self.assertIn("- reason one", made["body"])
        self.assertIn("Nothing has been stopped", made["body"])


class RepinTests(unittest.TestCase):
    def test_the_drop_that_re_pin_1678_hid_fails(self):
        # 2026-11-12T0055 to 2026-12-05T0646: about 755/s to 69/s at 16 players.
        rows = repin([output(755), output(760), output(750)], [output(69), output(70), output(68)], ["16"])
        self.assertEqual(len(rows), 1)
        level, before, after, shift, worse = rows[0]
        self.assertEqual((level, before, after), ("16", 755.0, 69.0))
        self.assertAlmostEqual(shift, -0.9086, places=3)
        self.assertTrue(worse)

    def test_a_drop_at_either_level_fails(self):
        base = [output(800)]
        slow_one = [OUTPUT.replace("goodput=209/s", "goodput=150/s").format(goodput=800, failed=0)]
        rows = repin(base, slow_one, ["1", "16"])
        self.assertEqual([(level, worse) for level, *_, worse in rows], [("1", True), ("16", False)])

    def test_noise_within_the_threshold_passes(self):
        rows = repin([output(value) for value in (800, 760, 892)], [output(value) for value in (745, 830, 707)], ["16"])
        self.assertEqual(rows[0][1:3], (800.0, 745.0))
        self.assertFalse(rows[0][4])

    def test_exactly_the_threshold_passes_and_just_beyond_it_fails(self):
        self.assertFalse(repin([output(1000)], [output(900)], ["16"])[0][4])
        self.assertTrue(repin([output(1000)], [output(899)], ["16"])[0][4])

    def test_a_gain_passes(self):
        self.assertFalse(repin([output(700)], [output(900)], ["16"])[0][4])

    def test_failed_commands_on_the_new_fixture_raise(self):
        with self.assertRaisesRegex(ValueError, "3 commands failed"):
            repin([output()], [output(failed=3)], ["16"])

    def test_no_base_goodput_raises(self):
        with self.assertRaisesRegex(ValueError, "median goodput at 16 players is 0/s"):
            repin([output(0)], [output(10)], ["16"])


if __name__ == "__main__":
    unittest.main()
