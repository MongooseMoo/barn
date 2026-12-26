import pathlib
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

import distribute_fixture as df

SHA = "61b6e03db71caa5664c8deb80d6c611c6f98af0e491dc4948a3a4621dcb2b6b5"
PATH = "/mnt/c/Users/Q/projects/mongoose/db/mongoose.db.new.2026-12-06T0050"


class ParsePin(unittest.TestCase):
    def test_reads_the_workflow_on_master(self):
        text = (pathlib.Path(__file__).parent.parent / df.PIN_FILE).read_text(encoding="utf-8")
        pin = df.parse_pin(text)
        self.assertIsNotNone(pin)
        self.assertTrue(df.valid_pin(pin), pin)
        sound = df.parse_pin(text, "SOUND_DB")
        self.assertIsNotNone(sound)
        self.assertTrue(df.valid_pin(sound, df.SOUND_NAME), sound)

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


class Sync(unittest.TestCase):
    def test_a_host_that_is_off_keeps_no_other_from_its_copy(self):
        filled = []
        off = subprocess.CalledProcessError(255, "ssh", stderr=b"no route")
        with tempfile.TemporaryDirectory() as directory, \
                mock.patch.object(df, "LOCAL_DIR", pathlib.Path(directory)), \
                mock.patch.object(df, "GUESTS", {"one": 1, "two": 2}), \
                mock.patch.object(df, "hylozoist_missing", side_effect=off), \
                mock.patch.object(df, "cluster_missing", return_value=True), \
                mock.patch.object(df, "fill_cluster", side_effect=lambda *_: filled.append("cluster")), \
                mock.patch.object(df, "guest_missing", side_effect=lambda guest, name: guest == "two"), \
                mock.patch.object(df, "fill_guest", side_effect=lambda guest, *_: filled.append(guest)):
            local = pathlib.Path(directory) / PATH.rpartition("/")[2]
            local.write_bytes(b"dump")
            with mock.patch.object(df, "pins", return_value={(PATH, df.local_sha256(local)): "master"}):
                self.assertEqual(df.sync(copy=True), 1)
        self.assertEqual(filled, ["cluster", "two"])

    def test_the_sound_catalog_goes_only_to_the_cluster(self):
        name = "sound.sqlite.2026-11-09T2239"
        filled = []
        with tempfile.TemporaryDirectory() as directory, \
                mock.patch.object(df, "LOCAL_DIR", pathlib.Path(directory)), \
                mock.patch.object(df, "hylozoist_missing", side_effect=AssertionError), \
                mock.patch.object(df, "guest_missing", side_effect=AssertionError), \
                mock.patch.object(df, "cluster_missing", return_value=True), \
                mock.patch.object(df, "fill_cluster", side_effect=lambda *_: filled.append("cluster")):
            local = pathlib.Path(directory) / name
            local.write_bytes(b"sounds")
            pin = (f"{df.FIXTURE_DIR}/{name}", df.local_sha256(local))
            with mock.patch.object(df, "pins", return_value={pin: "master"}):
                self.assertEqual(df.sync(copy=True), 0)
        self.assertEqual(filled, ["cluster"])


if __name__ == "__main__":
    unittest.main()
