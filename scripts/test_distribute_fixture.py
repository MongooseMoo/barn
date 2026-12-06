import pathlib
import sys
import unittest

import distribute_fixture as df

SHA = "61b6e03db71caa5664c8deb80d6c611c6f98af0e491dc4948a3a4621dcb2b6b5"
PATH = "/mnt/c/Users/Q/projects/mongoose/db/mongoose.db.new.2026-12-06T0050"


class ParsePin(unittest.TestCase):
    def test_reads_the_workflow_on_master(self):
        text = (pathlib.Path(__file__).parent.parent / df.PIN_FILE).read_text(encoding="utf-8")
        pin = df.parse_pin(text)
        self.assertIsNotNone(pin)
        self.assertTrue(df.valid_pin(pin), pin)

    def test_env_lines(self):
        text = f"env:\n  FIXTURE: {PATH}\n  FIXTURE_SHA256: {SHA}\n  SOUND_DB: /x\n"
        self.assertEqual(df.parse_pin(text), (PATH, SHA))

    def test_missing_checksum(self):
        self.assertIsNone(df.parse_pin(f"env:\n  FIXTURE: {PATH}\n"))


class ValidPin(unittest.TestCase):
    def test_dump_in_fixture_dir(self):
        self.assertTrue(df.valid_pin((PATH, SHA)))

    def test_other_file_refused(self):
        for path in ("/mnt/c/Users/Q/.ssh/id_ed25519",
                     "/mnt/c/Users/Q/projects/mongoose/db/sound.sqlite.2026-11-09T2239",
                     "/mnt/c/Users/Q/projects/mongoose/db/../db/mongoose.db.new.2026-12-06T0050",
                     PATH + "x"):
            self.assertFalse(df.valid_pin((path, SHA)), path)

    def test_bad_checksum_refused(self):
        self.assertFalse(df.valid_pin((PATH, SHA.upper())))
        self.assertFalse(df.valid_pin((PATH, SHA[:-1])))


class Run(unittest.TestCase):
    def test_script_reaches_stdin_with_lf_newlines(self):
        # Text mode wrote CRLF on Windows and bash on the hosts failed
        # `set -euo pipefail` with exit 2.
        echo = [sys.executable, "-c", "import sys; sys.stdout.write(repr(sys.stdin.buffer.read()))"]
        self.assertEqual(df.run(echo, "set -e\ntrue\n"), repr(b"set -e\ntrue\n"))


class PinRefs(unittest.TestCase):
    def test_forks_are_skipped(self):
        pulls = [
            {"head": {"sha": "a" * 40, "repo": {"full_name": df.REPO}}},
            {"head": {"sha": "b" * 40, "repo": {"full_name": "someone/barn"}}},
            {"head": {"sha": "c" * 40, "repo": None}},
        ]
        self.assertEqual(df.pin_refs(pulls), ["master", "a" * 40])


if __name__ == "__main__":
    unittest.main()
