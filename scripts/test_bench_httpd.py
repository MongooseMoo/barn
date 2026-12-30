import json
from pathlib import Path
import sys
import tempfile
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent))
from bench_httpd import edited, pin, point, saved_at, sentences, uncaught  # noqa: E402


def one_run(goodput, failed=0):
    return {"16": {"goodput": goodput, "p50_ms": goodput / 10, "p99_ms": goodput * 2, "failed": failed,
                   "server_cpu_s": 40.0, "server_cpu_wait_s": 2.0}}


class WorldTests(unittest.TestCase):
    def test_pinned_world_ends_in_its_time(self):
        self.assertGreater(saved_at(pin("FIXTURE")), 0)
        self.assertTrue(pin("SOUND_DB").startswith("sound.sqlite"))

    def test_saved_at_is_utc(self):
        self.assertEqual(saved_at("mongoose.db.new.1970-01-02T0001"), 86460)
        with self.assertRaises(SystemExit):
            saved_at("mongoose.db")


class EditTests(unittest.TestCase):
    # The first 70% of a save holds objects and sleeping tasks, the rest its verbs.
    def edit(self, text, edits):
        with tempfile.TemporaryDirectory() as folder:
            world, wanted = Path(folder, "world"), Path(folder, "edits.json")
            world.write_bytes(text)
            wanted.write_text(json.dumps(edits), encoding="utf-8")
            result = edited(world, wanted, Path(folder, "copy")).read_bytes()
            self.assertEqual(world.read_bytes(), text)
            return result

    def test_only_the_verb_changes(self):
        text = b"old();\n" + b"x" * 100 + b"\nold();\n"
        self.assertEqual(self.edit(text, [["old();", "newer();"]]), b"old();\n" + b"x" * 100 + b"\nnewer();\n")

    def test_no_match_or_two_matches_are_refused(self):
        for tail in (b"other();", b"old();\nold();"):
            with self.subTest(tail=tail), self.assertRaisesRegex(SystemExit, "edit 1"):
                self.edit(b"x" * 100 + tail, [["old();", "new();"]])


class ReportTests(unittest.TestCase):
    def test_point_takes_medians_and_adds_failures(self):
        row = point([one_run(30, 1), one_run(10), one_run(20, 2)], (16,))["16"]
        self.assertEqual(row, {"goodput": 20, "p50_ms": 2.0, "p99_ms": 40, "failed": 3,
                               "server_cpu_s": 40.0, "server_cpu_wait_s": 2.0, "goodput_runs": [30, 10, 20]})

    def test_sentences_compare_two_sides(self):
        text = sentences({"base": point([one_run(20)], (16,)), "head": point([one_run(30)], (16,))})
        self.assertIn("base, 16 clients: 20 correct pages a second", text)
        self.assertIn("head serves 1.50 times as many as base at 16 clients.", text)

    def test_uncaught_counts_handled(self):
        with tempfile.TemporaryDirectory() as folder:
            log = Path(folder, "latest.jsonl")
            log.write_text('{"msg":"uncaught exception","handled":true}\n{"msg":"uncaught exception"}\n{"msg":"other"}\n',
                           encoding="utf-8")
            self.assertEqual(uncaught(log), {"all": 2, "handled": 1})


if __name__ == "__main__":
    unittest.main()
